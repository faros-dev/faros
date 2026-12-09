package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
)

// ---- repo ----

func (a *app) repoCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "repo", Short: "List the repositories the organization can reach and turn reviews on or off"}

	// repos runs fn with the client and the organization's repositories.
	repos := func(cmd *cobra.Command, fn func(ctx context.Context, org string, cp farosv1.CodeProviderServiceClient, list []*farosv1.Repository) error) error {
		s, err := a.connect(true)
		if err != nil {
			return err
		}
		defer s.conn.Close()
		org, err := s.requireOrg()
		if err != nil {
			return err
		}
		cp := farosv1.NewCodeProviderServiceClient(s.conn)
		resp, err := cp.ListRepositories(cmd.Context(), &farosv1.ListRepositoriesRequest{Org: org})
		if err != nil {
			return err
		}
		return fn(cmd.Context(), org, cp, resp.GetRepositories())
	}

	list := &cobra.Command{
		Use:   "list",
		Short: "List repositories and whether they are reviewed",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return repos(cmd, func(_ context.Context, _ string, _ farosv1.CodeProviderServiceClient, list []*farosv1.Repository) error {
				if a.output == "json" {
					return a.print(&farosv1.ListRepositoriesResponse{Repositories: list}, nil)
				}
				if len(list) == 0 {
					fmt.Println("No repositories. Install a GitHub App on the account that owns them: faros github install")
					return nil
				}
				printRepositories(list)
				return nil
			})
		},
	}

	var all bool
	toggle := func(enabled bool) func(cmd *cobra.Command, args []string) error {
		return func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 && !all {
				return errors.New("name repositories as OWNER/NAME, or pass --all")
			}
			return repos(cmd, func(ctx context.Context, org string, cp farosv1.CodeProviderServiceClient, list []*farosv1.Repository) error {
				if len(list) == 0 {
					return errors.New("no repositories here yet: install a GitHub App on the account that owns them with `faros github install`")
				}
				chosen, err := chooseRepositories(list, args, all)
				if err != nil {
					return err
				}
				changed, err := setRepositoriesEnabled(ctx, cp, org, chosen, enabled)
				if err != nil {
					return err
				}
				for _, r := range changed {
					fmt.Printf("Reviews %s for %s.\n", onOff(enabled), r.GetFullName())
				}
				if len(changed) == 0 {
					fmt.Printf("Nothing to change: reviews were already %s.\n", onOff(enabled))
				}
				return nil
			})
		}
	}
	enable := &cobra.Command{
		Use:   "enable OWNER/NAME...",
		Short: "Turn reviews on for repositories",
		RunE:  toggle(true),
	}
	disable := &cobra.Command{
		Use:   "disable OWNER/NAME...",
		Short: "Turn reviews off for repositories",
		RunE:  toggle(false),
	}
	for _, c := range []*cobra.Command{enable, disable} {
		c.Flags().BoolVar(&all, "all", false, "every repository the organization can reach")
	}

	cmd.AddCommand(list, enable, disable)
	return cmd
}

// chooseRepositories picks the repositories named (owner/name, or a URL of
// one), or all of them. Every name must match.
func chooseRepositories(list []*farosv1.Repository, names []string, all bool) ([]*farosv1.Repository, error) {
	if all {
		return list, nil
	}
	var chosen []*farosv1.Repository
	for _, name := range names {
		want := strings.TrimSuffix(strings.Trim(name, "/"), ".git")
		if i := strings.Index(want, "github.com/"); i >= 0 {
			want = want[i+len("github.com/"):]
			if parts := strings.SplitN(want, "/", 3); len(parts) >= 2 {
				want = parts[0] + "/" + parts[1]
			}
		}
		found := false
		for _, r := range list {
			if strings.EqualFold(r.GetFullName(), want) {
				chosen = append(chosen, r)
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("no repository %q here: see `faros repo list`, or install the app on its account with `faros github install`", name)
		}
	}
	return chosen, nil
}

// setRepositoriesEnabled turns reviews on or off and returns the repositories
// whose setting changed.
func setRepositoriesEnabled(ctx context.Context, cp farosv1.CodeProviderServiceClient, org string, repos []*farosv1.Repository, enabled bool) ([]*farosv1.Repository, error) {
	var changed []*farosv1.Repository
	for _, r := range repos {
		if r.GetEnabled() == enabled {
			continue
		}
		updated, err := cp.UpdateRepository(ctx, &farosv1.UpdateRepositoryRequest{Org: org, Id: r.GetId(), Enabled: &enabled})
		if err != nil {
			return changed, fmt.Errorf("%s: %w", r.GetFullName(), err)
		}
		changed = append(changed, updated)
	}
	return changed, nil
}
