package server

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
	gh "github.com/faros-dev/faros/pkg/codeprovider/github"
	"github.com/faros-dev/faros/pkg/store"
)

const (
	maxInstructions     = 32 << 10
	maxRepoInstructions = 16 << 10
	maxSkillFiles       = 20
	maxSkillBytes       = 256 << 10
	maxPatterns         = 50
	maxPatternLength    = 200
	maxRuleSkills       = 10
	maxRunnerLabels     = 10
	repoInstructionFile = ".faros/review.md"
	// legacyRepoInstructionFile is read when repoInstructionFile is absent:
	// repositories set up before the project was renamed from reagent.
	legacyRepoInstructionFile = ".reagent/review.md"
	skillMainFile             = "SKILL.md"
)

// Permissions needed to decide how a pull request is reviewed: its changed
// files, and one file from its base branch.
var resolvePermissions = map[string]string{"pull_requests": "read", "contents": "read"}

var (
	configNameRE = regexp.MustCompile(`^[^\s].{0,78}[^\s]$|^[^\s]$`)
	skillNameRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

// supportedHarnesses are the harnesses a rule may select.
var supportedHarnesses = map[string]bool{defaultHarness: true}

// ---- deciding how to review a pull request ----

// runConfig is how one pull request will be reviewed.
type runConfig struct {
	RuleName         string
	PromptName       string
	PromptVersion    int32
	Instructions     string
	RepoInstructions string
	Skills           []store.SkillSnapshot
	RunnerLabels     []string
	Harness          string
	// Note and NoteAuthor come from a "/review" comment; see promptParts.
	Note       string
	NoteAuthor string
	// Earlier is the review the pull request already had, if any; see
	// earlierReview. It is looked up when the run is queued, not by
	// resolveConfig, because it depends on the runs and not on the rules.
	Earlier *earlierReview
	// ModelCredentialID is nil for the runner's own login.
	ModelCredentialID   *string
	ModelCredentialName string
	// ModelCredentialSource is store.CredentialRule or store.CredentialDefault.
	ModelCredentialSource string
}

func defaultRunConfig() *runConfig {
	return &runConfig{Instructions: defaultInstructions, Harness: defaultHarness}
}

// ruleMatches reports whether a rule applies. files is consulted only when
// the rule restricts paths.
func ruleMatches(r *store.Rule, repository, baseBranch string, files func() ([]string, error)) (bool, error) {
	if !matchAny(r.Repositories, repository) || !matchAny(r.BaseBranches, baseBranch) {
		return false, nil
	}
	if len(r.Paths) == 0 {
		return true, nil
	}
	changed, err := files()
	if err != nil {
		return false, err
	}
	for _, f := range changed {
		if matchAny(r.Paths, f) {
			return true, nil
		}
	}
	return false, nil
}

// resolveConfig works out how a pull request is reviewed: the first enabled
// rule that matches decides, and without one the built-in behaviour applies.
//
// skip is non-empty when the pull request should not be reviewed
// automatically. A config is returned even then, so a person who starts the
// review by hand still gets one.
func (s *Server) resolveConfig(ctx context.Context, t *store.RepositoryTarget, pr *gh.PullRequest) (cfg *runConfig, skip string, err error) {
	rules, err := s.store.ListRules(ctx, t.Repository.OrgID)
	if err != nil {
		return nil, "", err
	}

	// One token serves everything below, and is only minted if needed.
	var api *gh.API
	client := func() (*gh.API, error) {
		if api == nil {
			var err error
			if api, err = s.repoAPI(ctx, t, resolvePermissions); err != nil {
				return nil, err
			}
		}
		return api, nil
	}
	var changed []string
	fetched := false
	files := func() ([]string, error) {
		if fetched {
			return changed, nil
		}
		c, err := client()
		if err != nil {
			return nil, err
		}
		list, err := c.ListChangedFiles(ctx, t.Repository.FullName, pr.Number)
		if err != nil {
			return nil, err
		}
		for _, f := range list {
			changed = append(changed, f.Filename)
		}
		fetched = true
		return changed, nil
	}

	cfg = defaultRunConfig()
	var matched *store.Rule
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		ok, err := ruleMatches(r, t.Repository.FullName, pr.Base.Ref, files)
		if err != nil {
			return nil, "", fmt.Errorf("evaluate rule %q: %w", r.Name, err)
		}
		if ok {
			matched = r
			break
		}
	}

	reviewDrafts := false
	if matched != nil {
		cfg.RuleName = matched.Name
		if matched.Skip {
			skip = fmt.Sprintf("rule %q skips this pull request", matched.Name)
		} else {
			reviewDrafts = matched.ReviewDrafts
			cfg.RunnerLabels = matched.RunnerLabels
			if matched.Harness != "" {
				cfg.Harness = matched.Harness
			}
			if matched.PromptID != nil {
				p, err := s.store.GetPrompt(ctx, t.Repository.OrgID, *matched.PromptID)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					return nil, "", err
				}
				if err == nil {
					cfg.PromptName, cfg.PromptVersion, cfg.Instructions = p.Name, p.Version, p.Instructions
				}
			}
			if len(matched.SkillIDs) > 0 {
				all, err := s.store.ListSkills(ctx, t.Repository.OrgID)
				if err != nil {
					return nil, "", err
				}
				wanted := map[string]bool{}
				for _, id := range matched.SkillIDs {
					wanted[id] = true
				}
				for _, k := range all {
					if wanted[k.ID] {
						cfg.Skills = append(cfg.Skills, store.SkillSnapshot{Name: k.Name, Description: k.Description, Files: k.Files})
					}
				}
			}
		}
	}
	// Model: the rule's credential, else the org's default, else whatever the
	// runner is logged in to. A credential set on the runner that takes the
	// run replaces the default, not the rule's; see runnerCredential.
	var cred *store.ModelCredential
	source := store.CredentialRule
	if matched != nil && !matched.Skip && matched.ModelCredentialID != nil {
		if cred, err = s.store.GetModelCredential(ctx, t.Repository.OrgID, *matched.ModelCredentialID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, "", err
		}
	}
	if cred == nil {
		source = store.CredentialDefault
		if cred, err = s.store.DefaultModelCredential(ctx, t.Repository.OrgID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, "", err
		}
	}
	if cred != nil {
		cfg.ModelCredentialID, cfg.ModelCredentialName, cfg.ModelCredentialSource = &cred.ID, cred.Name, source
	}

	if skip == "" && pr.Draft && !reviewDrafts {
		skip = "drafts are reviewed once marked ready"
	}

	// The repository's own instructions come from the base branch, which its
	// maintainers control, never from the pull request. Failing to read them
	// does not stop the review.
	if c, err := client(); err != nil {
		s.log.Warn("could not read repository instructions", "repository", t.Repository.FullName, "error", err)
	} else {
		for _, file := range []string{repoInstructionFile, legacyRepoInstructionFile} {
			text, found, err := c.GetFile(ctx, t.Repository.FullName, file, pr.Base.SHA, maxRepoInstructions)
			if err != nil {
				s.log.Warn("could not read repository instructions", "repository", t.Repository.FullName, "file", file, "error", err)
				break
			}
			if found {
				cfg.RepoInstructions = text
				break
			}
		}
	}
	return cfg, skip, nil
}

func (c *runConfig) prompt(pr *gh.PullRequest) string {
	return buildPrompt(promptParts{
		BaseSHA:          pr.Base.SHA,
		HeadSHA:          pr.Head.SHA,
		Title:            pr.Title,
		Instructions:     c.Instructions,
		RepoInstructions: c.RepoInstructions,
		Note:             c.Note,
		NoteAuthor:       c.NoteAuthor,
		Earlier:          c.Earlier,
	})
}

// earlierReview finds the review the pull request already had, with its
// findings, for the prompt of the one that follows it. Nil when there is
// none. A failure to look it up is logged and the review goes ahead without:
// the earlier review is help, not a condition.
func (s *Server) earlierReview(ctx context.Context, t *store.RepositoryTarget, pr *gh.PullRequest) *earlierReview {
	run, err := s.store.LatestFinishedReview(ctx, t.Repository.ID, int32(pr.Number))
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		s.log.Warn("could not look up the earlier review", "repository", t.Repository.FullName, "pr", pr.Number, "error", err)
		return nil
	}
	findings, err := s.store.ListFindings(ctx, run.ID)
	if err != nil {
		s.log.Warn("could not read the earlier review's findings", "repository", t.Repository.FullName, "pr", pr.Number, "error", err)
		return nil
	}
	return &earlierReview{HeadSHA: run.HeadSHA, Summary: run.Summary, Findings: findings}
}

// ---- ConfigService ----

type configService struct {
	farosv1.UnimplementedConfigServiceServer
	s *Server
}

func validName(name, what string) (string, error) {
	name = strings.TrimSpace(name)
	if !configNameRE.MatchString(name) {
		return "", status.Errorf(codes.InvalidArgument, "%s name must be 1-80 characters", what)
	}
	return name, nil
}

func validInstructions(text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", status.Error(codes.InvalidArgument, "instructions cannot be empty")
	}
	if len(text) > maxInstructions {
		return "", status.Errorf(codes.InvalidArgument, "instructions must be at most %d KB", maxInstructions>>10)
	}
	if !utf8.ValidString(text) {
		return "", status.Error(codes.InvalidArgument, "instructions must be valid UTF-8 text")
	}
	return text, nil
}

func promptPB(p *store.Prompt) *farosv1.Prompt {
	return &farosv1.Prompt{
		Id: p.ID, Name: p.Name, Instructions: p.Instructions, Version: p.Version,
		UpdatedAt: ts(p.UpdatedAt), RuleCount: p.RuleCount,
	}
}

func (c *configService) ListPrompts(ctx context.Context, req *farosv1.ListPromptsRequest) (*farosv1.ListPromptsResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	prompts, err := c.s.store.ListPrompts(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	resp := &farosv1.ListPromptsResponse{DefaultInstructions: defaultInstructions}
	for _, p := range prompts {
		resp.Prompts = append(resp.Prompts, promptPB(p))
	}
	return resp, nil
}

func (c *configService) CreatePrompt(ctx context.Context, req *farosv1.CreatePromptRequest) (*farosv1.Prompt, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	name, err := validName(req.GetName(), "prompt")
	if err != nil {
		return nil, err
	}
	text, err := validInstructions(req.GetInstructions())
	if err != nil {
		return nil, err
	}
	p, err := c.s.store.CreatePrompt(ctx, org.ID, name, text, currentUser(ctx).ID)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.AlreadyExists, "a prompt named %q already exists", name)
	}
	if err != nil {
		return nil, err
	}
	return promptPB(p), nil
}

func (c *configService) UpdatePrompt(ctx context.Context, req *farosv1.UpdatePromptRequest) (*farosv1.Prompt, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	current, err := c.s.store.GetPrompt(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	name := current.Name
	if strings.TrimSpace(req.GetName()) != "" {
		if name, err = validName(req.GetName(), "prompt"); err != nil {
			return nil, err
		}
	}
	text, err := validInstructions(req.GetInstructions())
	if err != nil {
		return nil, err
	}
	p, err := c.s.store.UpdatePrompt(ctx, org.ID, current.ID, name, text, currentUser(ctx).ID)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.AlreadyExists, "a prompt named %q already exists", name)
	}
	if err != nil {
		return nil, err
	}
	return promptPB(p), nil
}

func (c *configService) DeletePrompt(ctx context.Context, req *farosv1.DeletePromptRequest) (*farosv1.DeletePromptResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	if err := c.s.store.DeletePrompt(ctx, org.ID, req.GetId()); err != nil {
		return nil, err
	}
	return &farosv1.DeletePromptResponse{}, nil
}

// ---- skills ----

func skillPB(k *store.Skill, withFiles bool) *farosv1.Skill {
	files, bytes := k.Size()
	pb := &farosv1.Skill{
		Id: k.ID, Name: k.Name, Description: k.Description, FileCount: files, TotalBytes: bytes,
		Version: k.Version, UpdatedAt: ts(k.UpdatedAt), RuleCount: k.RuleCount,
	}
	if withFiles {
		for _, f := range k.Files {
			pb.Files = append(pb.Files, &farosv1.SkillSource{Path: f.Path, Content: f.Content})
		}
	}
	return pb
}

// validSkillFiles checks and normalises a skill's files. Paths end up on a
// runner's disk, so they must stay inside the skill's directory.
func validSkillFiles(in []*farosv1.SkillSource) ([]store.SkillFile, error) {
	if len(in) == 0 {
		return nil, status.Errorf(codes.InvalidArgument, "a skill needs at least a %s file", skillMainFile)
	}
	if len(in) > maxSkillFiles {
		return nil, status.Errorf(codes.InvalidArgument, "a skill can have at most %d files", maxSkillFiles)
	}
	seen := map[string]bool{}
	total := 0
	hasMain := false
	out := make([]store.SkillFile, 0, len(in))
	for _, f := range in {
		p := strings.TrimSpace(f.GetPath())
		clean := path.Clean(p)
		switch {
		case p == "" || len(p) > 200:
			return nil, status.Error(codes.InvalidArgument, "file paths must be 1-200 characters")
		case clean != p || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "../") || p == ".." || strings.Contains(p, "\\") || strings.ContainsRune(p, 0):
			return nil, status.Errorf(codes.InvalidArgument, "file path %q must be a plain relative path such as docs/errors.md", p)
		case seen[strings.ToLower(p)]:
			return nil, status.Errorf(codes.InvalidArgument, "file path %q is listed twice", p)
		case !utf8.ValidString(f.GetContent()):
			return nil, status.Errorf(codes.InvalidArgument, "file %q must be UTF-8 text", p)
		}
		seen[strings.ToLower(p)] = true
		hasMain = hasMain || p == skillMainFile
		total += len(f.GetContent())
		out = append(out, store.SkillFile{Path: p, Content: f.GetContent()})
	}
	if total > maxSkillBytes {
		return nil, status.Errorf(codes.InvalidArgument, "a skill's files can total at most %d KB", maxSkillBytes>>10)
	}
	if !hasMain {
		return nil, status.Errorf(codes.InvalidArgument, "a skill needs a %s file at its top level", skillMainFile)
	}
	return out, nil
}

func validDescription(d string) (string, error) {
	d = strings.Join(strings.Fields(d), " ")
	if len(d) > 300 {
		return "", status.Error(codes.InvalidArgument, "description must be at most 300 characters")
	}
	return d, nil
}

func (c *configService) ListSkills(ctx context.Context, req *farosv1.ListSkillsRequest) (*farosv1.ListSkillsResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	skills, err := c.s.store.ListSkills(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	resp := &farosv1.ListSkillsResponse{}
	for _, k := range skills {
		resp.Skills = append(resp.Skills, skillPB(k, false))
	}
	return resp, nil
}

func (c *configService) GetSkill(ctx context.Context, req *farosv1.GetSkillRequest) (*farosv1.Skill, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	k, err := c.s.store.GetSkill(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	return skillPB(k, true), nil
}

func (c *configService) CreateSkill(ctx context.Context, req *farosv1.CreateSkillRequest) (*farosv1.Skill, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.GetName())
	if !skillNameRE.MatchString(name) {
		return nil, status.Error(codes.InvalidArgument, "skill name must be 1-63 lowercase letters, digits and dashes")
	}
	desc, err := validDescription(req.GetDescription())
	if err != nil {
		return nil, err
	}
	files, err := validSkillFiles(req.GetFiles())
	if err != nil {
		return nil, err
	}
	k, err := c.s.store.CreateSkill(ctx, org.ID, name, desc, files)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.AlreadyExists, "a skill named %q already exists", name)
	}
	if err != nil {
		return nil, err
	}
	return skillPB(k, true), nil
}

func (c *configService) UpdateSkill(ctx context.Context, req *farosv1.UpdateSkillRequest) (*farosv1.Skill, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	desc, err := validDescription(req.GetDescription())
	if err != nil {
		return nil, err
	}
	files, err := validSkillFiles(req.GetFiles())
	if err != nil {
		return nil, err
	}
	k, err := c.s.store.UpdateSkill(ctx, org.ID, req.GetId(), desc, files)
	if err != nil {
		return nil, err
	}
	return skillPB(k, true), nil
}

func (c *configService) DeleteSkill(ctx context.Context, req *farosv1.DeleteSkillRequest) (*farosv1.DeleteSkillResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	if err := c.s.store.DeleteSkill(ctx, org.ID, req.GetId()); err != nil {
		return nil, err
	}
	return &farosv1.DeleteSkillResponse{}, nil
}

// ---- rules ----

func rulePB(r *store.Rule) *farosv1.Rule {
	return &farosv1.Rule{
		Id: r.ID, Name: r.Name, Enabled: r.Enabled, Position: r.Position, UpdatedAt: ts(r.UpdatedAt),
		Match: &farosv1.RuleMatch{Repositories: r.Repositories, BaseBranches: r.BaseBranches, Paths: r.Paths},
		Action: &farosv1.RuleAction{
			Skip: r.Skip, PromptId: deref(r.PromptID), SkillIds: r.SkillIDs, ReviewDrafts: r.ReviewDrafts,
			RunnerLabels: r.RunnerLabels, Harness: r.Harness, ModelCredentialId: deref(r.ModelCredentialID),
		},
	}
}

// validPatterns trims, deduplicates and checks a list of globs.
func validPatterns(in []string, what string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, p := range in {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		if len(p) > maxPatternLength {
			return nil, status.Errorf(codes.InvalidArgument, "%s pattern %q is longer than %d characters", what, p[:40]+"…", maxPatternLength)
		}
		if _, err := compileGlob(p); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "%s pattern %q is not valid", what, p)
		}
		seen[p] = true
		out = append(out, p)
	}
	if len(out) > maxPatterns {
		return nil, status.Errorf(codes.InvalidArgument, "at most %d %s patterns", maxPatterns, what)
	}
	return out, nil
}

// buildRule validates a rule's fields, including that the prompt and skills
// it refers to belong to the same org.
func (c *configService) buildRule(ctx context.Context, orgID, name string, enabled bool, m *farosv1.RuleMatch, a *farosv1.RuleAction) (*store.Rule, error) {
	name, err := validName(name, "rule")
	if err != nil {
		return nil, err
	}
	r := &store.Rule{OrgID: orgID, Name: name, Enabled: enabled}
	if r.Repositories, err = validPatterns(m.GetRepositories(), "repository"); err != nil {
		return nil, err
	}
	if r.BaseBranches, err = validPatterns(m.GetBaseBranches(), "branch"); err != nil {
		return nil, err
	}
	if r.Paths, err = validPatterns(m.GetPaths(), "path"); err != nil {
		return nil, err
	}
	if a.GetSkip() {
		// A skip rule carries nothing else; stale settings would mislead.
		r.Skip = true
		return r, nil
	}
	r.ReviewDrafts = a.GetReviewDrafts()
	if h := strings.TrimSpace(a.GetHarness()); h != "" {
		if !supportedHarnesses[h] {
			return nil, status.Errorf(codes.InvalidArgument, "harness %q is not supported yet; use %s", h, defaultHarness)
		}
		r.Harness = h
	}
	if id := a.GetPromptId(); id != "" {
		if _, err := c.s.store.GetPrompt(ctx, orgID, id); errors.Is(err, store.ErrNotFound) {
			return nil, status.Error(codes.InvalidArgument, "the selected prompt does not exist")
		} else if err != nil {
			return nil, err
		}
		r.PromptID = &id
	}
	if id := a.GetModelCredentialId(); id != "" {
		if _, err := c.s.store.GetModelCredential(ctx, orgID, id); errors.Is(err, store.ErrNotFound) {
			return nil, status.Error(codes.InvalidArgument, "the selected model credential does not exist")
		} else if err != nil {
			return nil, err
		}
		r.ModelCredentialID = &id
	}
	seen := map[string]bool{}
	for _, id := range a.GetSkillIds() {
		if id != "" && !seen[id] {
			seen[id] = true
			r.SkillIDs = append(r.SkillIDs, id)
		}
	}
	if len(r.SkillIDs) > maxRuleSkills {
		return nil, status.Errorf(codes.InvalidArgument, "a rule can attach at most %d skills", maxRuleSkills)
	}
	if n, err := c.s.store.CountSkills(ctx, orgID, r.SkillIDs); err != nil {
		return nil, err
	} else if n != len(r.SkillIDs) {
		return nil, status.Error(codes.InvalidArgument, "one of the selected skills does not exist")
	}
	labelSeen := map[string]bool{}
	for _, l := range a.GetRunnerLabels() {
		l = strings.TrimSpace(l)
		if l == "" || labelSeen[l] {
			continue
		}
		if !labelRE.MatchString(l) {
			return nil, status.Errorf(codes.InvalidArgument, "invalid runner label %q", l)
		}
		labelSeen[l] = true
		r.RunnerLabels = append(r.RunnerLabels, l)
	}
	if len(r.RunnerLabels) > maxRunnerLabels {
		return nil, status.Errorf(codes.InvalidArgument, "at most %d runner labels", maxRunnerLabels)
	}
	return r, nil
}

func (c *configService) ListRules(ctx context.Context, req *farosv1.ListRulesRequest) (*farosv1.ListRulesResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	return c.listRules(ctx, org.ID)
}

func (c *configService) listRules(ctx context.Context, orgID string) (*farosv1.ListRulesResponse, error) {
	rules, err := c.s.store.ListRules(ctx, orgID)
	if err != nil {
		return nil, err
	}
	resp := &farosv1.ListRulesResponse{}
	for i, r := range rules {
		// Positions shown are always 1..n, whatever gaps deletes left behind.
		r.Position = int32(i + 1)
		resp.Rules = append(resp.Rules, rulePB(r))
	}
	return resp, nil
}

func (c *configService) CreateRule(ctx context.Context, req *farosv1.CreateRuleRequest) (*farosv1.Rule, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	r, err := c.buildRule(ctx, org.ID, req.GetName(), req.GetEnabled(), req.GetMatch(), req.GetAction())
	if err != nil {
		return nil, err
	}
	created, err := c.s.store.CreateRule(ctx, r)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.AlreadyExists, "a rule named %q already exists", r.Name)
	}
	if err != nil {
		return nil, err
	}
	return rulePB(created), nil
}

func (c *configService) UpdateRule(ctx context.Context, req *farosv1.UpdateRuleRequest) (*farosv1.Rule, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	r, err := c.buildRule(ctx, org.ID, req.GetName(), req.GetEnabled(), req.GetMatch(), req.GetAction())
	if err != nil {
		return nil, err
	}
	r.ID = req.GetId()
	updated, err := c.s.store.UpdateRule(ctx, r)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.AlreadyExists, "a rule named %q already exists", r.Name)
	}
	if err != nil {
		return nil, err
	}
	return rulePB(updated), nil
}

func (c *configService) DeleteRule(ctx context.Context, req *farosv1.DeleteRuleRequest) (*farosv1.DeleteRuleResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	if err := c.s.store.DeleteRule(ctx, org.ID, req.GetId()); err != nil {
		return nil, err
	}
	return &farosv1.DeleteRuleResponse{}, nil
}

func (c *configService) ReorderRules(ctx context.Context, req *farosv1.ReorderRulesRequest) (*farosv1.ListRulesResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	if err := c.s.store.ReorderRules(ctx, org.ID, req.GetIds()); errors.Is(err, store.ErrConflict) {
		return nil, status.Error(codes.FailedPrecondition, "the rules changed in the meantime; reload and try again")
	} else if err != nil {
		return nil, err
	}
	return c.listRules(ctx, org.ID)
}

func (c *configService) PreviewReview(ctx context.Context, req *farosv1.PreviewReviewRequest) (*farosv1.PreviewReviewResponse, error) {
	org, err := c.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	t, pr, err := c.s.loadPullRequest(ctx, org, req.GetRepositoryId(), req.GetPullRequestNumber())
	if err != nil {
		return nil, err
	}
	cfg, skip, err := c.s.resolveConfig(ctx, t, pr)
	if err != nil {
		return nil, githubError(err)
	}
	// The same checks a webhook applies before the rules are consulted.
	switch {
	case !t.Repository.Enabled:
		skip = "reviews are off for this repository"
	case pr.State != "open":
		skip = "the pull request is " + pr.State
	case pr.FromFork():
		skip = "pull requests from forks are reviewed only when started by hand"
	}
	// The preview shows the prompt a review queued now would get.
	cfg.Earlier = c.s.earlierReview(ctx, t, pr)
	resp := &farosv1.PreviewReviewResponse{
		WouldReview:            skip == "",
		SkipReason:             skip,
		RuleName:               cfg.RuleName,
		PromptName:             cfg.PromptName,
		RunnerLabels:           cfg.RunnerLabels,
		Harness:                cfg.Harness,
		RepositoryInstructions: cfg.RepoInstructions != "",
		Prompt:                 cfg.prompt(pr),
		ModelCredentialName:    cfg.ModelCredentialName,
	}
	for _, k := range cfg.Skills {
		resp.SkillNames = append(resp.SkillNames, k.Name)
	}
	return resp, nil
}
