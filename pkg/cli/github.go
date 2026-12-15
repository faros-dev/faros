package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
)

// ---- github ----

func (a *app) githubCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "github", Short: "Connect GitHub: list the apps and accounts, install an app on your repositories"}

	list := &cobra.Command{
		Use:   "list",
		Short: "List the GitHub Apps and accounts this organization reviews through",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := a.connect(true)
			if err != nil {
				return err
			}
			defer s.conn.Close()
			org, err := s.requireOrg()
			if err != nil {
				return err
			}
			resp, err := farosv1.NewCodeProviderServiceClient(s.conn).ListConnections(cmd.Context(), &farosv1.ListConnectionsRequest{Org: org})
			if err != nil {
				return err
			}
			return a.print(resp, func(w *tabwriter.Writer) {
				fmt.Fprintln(w, "NAME\tKIND\tSCOPE\tOWNER\tWEBHOOKS")
				for _, c := range resp.GetConnections() {
					kind, owner := "app", c.GetGithub().GetOwnerLogin()
					if u := c.GetGithubUser(); u != nil {
						kind, owner = "account", u.GetLogin()
					}
					webhooks := "active"
					if !c.GetWebhooksActive() {
						webhooks = "inactive"
					}
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", connectionName(c), kind, trimEnum(c.GetScope().String(), "CONNECTION_SCOPE_"), orDash(owner), webhooks)
				}
			})
		},
	}

	var noBrowser, noWait bool
	var timeout time.Duration
	install := &cobra.Command{
		Use:   "install [APP]",
		Short: "Install a GitHub App on an account and pick the repositories to review",
		Long: `Install a GitHub App on an account and pick the repositories to review.

Opens GitHub in the browser, where you choose the account and repositories.
GitHub sends you back to the server, which binds the installation to this
organization. Without APP, the server's shared app is used, or the only app
there is. The command waits until the repositories show up here, then lists
them; turn reviews on with "faros repo enable".`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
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
			conns, err := cp.ListConnections(ctx, &farosv1.ListConnectionsRequest{Org: org})
			if err != nil {
				return err
			}
			var name string
			if len(args) == 1 {
				name = args[0]
			}
			app, err := pickGitHubApp(conns, name)
			if err != nil {
				return err
			}
			before, err := installationSnapshot(ctx, cp, org)
			if err != nil {
				return err
			}
			if err := startGitHubInstall(ctx, cp, org, app, noBrowser); err != nil {
				return err
			}
			if noWait {
				return nil
			}
			repos, err := waitForRepositories(ctx, cp, org, before, timeout)
			if err != nil {
				return err
			}
			fmt.Println()
			if len(repos) == 0 {
				fmt.Println("The app is installed but was given no repositories. On GitHub, open the installation and select some.")
				return nil
			}
			printRepositories(repos)
			fmt.Println("\nReviews are off until you turn them on: faros repo enable OWNER/NAME, or --all.")
			return nil
		},
	}
	install.Flags().BoolVar(&noBrowser, "no-browser", false, "do not try to open a browser")
	install.Flags().BoolVar(&noWait, "no-wait", false, "return once GitHub is opened, without waiting for the repositories to arrive")
	install.Flags().DurationVar(&timeout, "timeout", 15*time.Minute, "how long to wait for the installation to finish on GitHub")

	cmd.AddCommand(list, install)
	return cmd
}

func connectionName(c *farosv1.Connection) string {
	return firstNonEmpty(c.GetName(), c.GetGithub().GetSlug(), c.GetGithubUser().GetLogin(), c.GetId())
}

// pickGitHubApp chooses the GitHub App to install: the one named (by name,
// slug or ID), else the server's shared app, else the only one.
func pickGitHubApp(conns *farosv1.ListConnectionsResponse, name string) (*farosv1.Connection, error) {
	var apps []*farosv1.Connection
	for _, c := range conns.GetConnections() {
		if c.GetGithub() != nil {
			apps = append(apps, c)
		}
	}
	if name != "" {
		for _, c := range apps {
			if strings.EqualFold(c.GetName(), name) || strings.EqualFold(c.GetGithub().GetSlug(), name) || c.GetId() == name {
				return c, nil
			}
		}
		return nil, fmt.Errorf("no GitHub App %q: see `faros github list`", name)
	}
	switch len(apps) {
	case 0:
		if conns.GetCanCreateInstanceConnection() {
			return nil, errors.New("this server has no GitHub App yet. You are an instance administrator: create the shared one under GitHub Apps in the web UI, then run this again")
		}
		return nil, errors.New("this server has no GitHub App yet; ask whoever runs it to create the shared one under GitHub Apps")
	case 1:
		return apps[0], nil
	}
	for _, c := range apps {
		if c.GetScope() == farosv1.ConnectionScope_CONNECTION_SCOPE_INSTANCE {
			return c, nil
		}
	}
	names := make([]string, 0, len(apps))
	for _, c := range apps {
		names = append(names, connectionName(c))
	}
	return nil, fmt.Errorf("several GitHub Apps are connected (%s); name one", strings.Join(names, ", "))
}

// startGitHubInstall sends the browser to GitHub to install app for org.
func startGitHubInstall(ctx context.Context, cp farosv1.CodeProviderServiceClient, org string, app *farosv1.Connection, noBrowser bool) error {
	res, err := cp.StartInstallation(ctx, &farosv1.StartInstallationRequest{Org: org, ConnectionId: app.GetId()})
	if err != nil {
		return err
	}
	if res.GetUrl() == "" {
		return errors.New("the server did not return an installation URL")
	}
	fmt.Printf("Install %s on GitHub: pick the account that owns your repositories and the repositories to review.\n\n    %s\n\n", connectionName(app), res.GetUrl())
	if !noBrowser {
		openBrowser(res.GetUrl())
	}
	return nil
}

// installPollInterval is how often the server is asked whether GitHub has
// finished an installation. Tests shorten it.
var installPollInterval = 3 * time.Second

// installationSnapshot describes what an installation leaves behind when it
// finishes: the repositories, and each installation with what it covers. An
// installation changed on GitHub is a different snapshot even when the number
// of repositories stays the same.
func installationSnapshot(ctx context.Context, cp farosv1.CodeProviderServiceClient, org string) (string, error) {
	repos, err := cp.ListRepositories(ctx, &farosv1.ListRepositoriesRequest{Org: org})
	if err != nil {
		return "", err
	}
	insts, err := cp.ListInstallations(ctx, &farosv1.ListInstallationsRequest{Org: org})
	if err != nil {
		return "", err
	}
	var parts []string
	for _, r := range repos.GetRepositories() {
		parts = append(parts, "repo:"+r.GetId())
	}
	for _, i := range insts.GetInstallations() {
		parts = append(parts, fmt.Sprintf("inst:%s:%d:%t:%t", i.GetId(), i.GetRepositoryCount(), i.GetAllRepositories(), i.GetSuspended()))
	}
	sort.Strings(parts)
	return strings.Join(parts, "\n"), nil
}

// waitForRepositories polls until the installations or repositories differ
// from the snapshot taken before GitHub was opened, and returns the
// repositories then.
func waitForRepositories(ctx context.Context, cp farosv1.CodeProviderServiceClient, org, before string, timeout time.Duration) ([]*farosv1.Repository, error) {
	fmt.Println("Waiting for GitHub... (Ctrl-C stops waiting; the installation still finishes on its own)")
	deadline := time.Now().Add(timeout)
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(installPollInterval):
		}
		now, err := installationSnapshot(ctx, cp, org)
		if err != nil {
			return nil, err
		}
		if now != before {
			resp, err := cp.ListRepositories(ctx, &farosv1.ListRepositoriesRequest{Org: org})
			if err != nil {
				return nil, err
			}
			return resp.GetRepositories(), nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("nothing arrived from GitHub in %s. If GitHub only let you request the installation, an owner of the account has to approve it; run this again afterwards", timeout)
		}
	}
}

func printRepositories(repos []*farosv1.Repository) {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "REPOSITORY\tREVIEWS\tAUTO REVIEW\tFOLLOW-UP ISSUES\tSOURCE")
	for _, r := range repos {
		source := "app"
		if r.GetManual() {
			source = "added by hand"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", r.GetFullName(), onOff(r.GetEnabled()), onOff(r.GetAutoReview()), onOff(r.GetFollowUpIssues()), source)
	}
	w.Flush()
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}
