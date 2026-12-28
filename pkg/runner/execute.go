package runner

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
)

const (
	defaultRunTimeout = 15 * time.Minute
	maxRunTimeout     = 2 * time.Hour
	maxFindings       = 50
	maxFindingBody    = 8000
	maxSummary        = 20000
	// maxReply bounds a follow-up's answer; a comment holds 65536 characters.
	maxReply = 30000
	// maxCommitMessage and maxPRTitle bound what describes a change.
	maxCommitMessage = 5000
	maxPRTitle       = 200
	// maxDigestLines, maxDigestLine and maxDigestNote bound a digest's answer.
	maxDigestLines = 200
	maxDigestLine  = 1000
	maxDigestNote  = 2000
	// HarnessClaudeCode is the default harness.
	HarnessClaudeCode = "claude-code"
)

// reviewOutput is what every harness adapter must produce: a summary and
// findings for a review, a reply for a follow-up.
type reviewOutput struct {
	Summary  string          `json:"summary"`
	Findings []reviewFinding `json:"findings"`
	// Reply is nil when the answer has none. A follow-up may answer with an
	// empty one: nothing in the thread was addressed to the reviewer.
	Reply *string `json:"reply"`
	// CommitMessage is set by a follow-up that changed the code and means the
	// change to be kept. PRTitle and PRBody describe a pull request for it.
	CommitMessage string `json:"commit_message"`
	PRTitle       string `json:"pull_request_title"`
	PRBody        string `json:"pull_request_body"`
	// AfterMerge is set by a follow-up that was asked to make its change
	// once the pull request is merged: what is to be done then, in the
	// harness's words. The server asks again when the merge happens.
	AfterMerge string `json:"after_merge"`
	// Files is what the harness changed in the checkout; set by the runner,
	// not by the harness.
	Files []*farosv1.FileChange `json:"-"`
	// Items and Note are a digest's answer. Items is nil for anything else.
	Items []digestLine `json:"items"`
	Note  string       `json:"note"`
}

// digestLine is one line of a digest, about the event with Key.
type digestLine struct {
	Key  string `json:"key"`
	Text string `json:"text"`
}

// digestNote tells the harness it has no checkout for a digest.
const digestNote = `

## Where you are

The current directory is empty: a digest has no repository checked out. Everything you need is in this prompt. Do not run commands or look for files; write the answer.`

// harnessTask is what a harness is asked to do.
type harnessTask struct {
	// Dir is the repository, checked out at the pull request's head.
	Dir    string
	Prompt string
	// Schema is the JSON Schema the answer must satisfy.
	Schema string
	// ReadDirs are further directories the harness may read.
	ReadDirs []string
	// Model is nil when the harness should use this machine's own login.
	Model *farosv1.ModelAccess
	// Box is nil for a run that executes nothing; otherwise the harness may
	// run commands, confined by it.
	Box *sandbox
	// MayEdit lets the harness edit files in Dir.
	MayEdit bool
	// DenyRead are paths the harness's own file tools may not read, whatever
	// the settings it runs with allow.
	DenyRead []string
	// Log, when set, gets what the harness did with its tools: every call at
	// debug, and at a higher level the calls that reached outside Dir and
	// ReadDirs or were refused.
	Log *slog.Logger
}

type reviewFinding struct {
	Path       string `json:"path"`
	StartLine  int32  `json:"start_line"`
	EndLine    int32  `json:"end_line"`
	Severity   string `json:"severity"`
	Body       string `json:"body"`
	Suggestion string `json:"suggestion"`
}

// harness runs a coding agent over a checkout and returns its review.
type harness interface {
	// Review does the task and returns the harness's answer. emit reports
	// progress.
	Review(ctx context.Context, task harnessTask, emit func(kind, text string)) (*reviewOutput, error)
}

// harnesses are the adapters this runner can execute.
var harnesses = map[string]harness{
	HarnessClaudeCode: claudeCode{},
}

var (
	shaRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	refRE = regexp.MustCompile(`^refs/[A-Za-z0-9._/-]+$`)
)

// messageSink is where a run's messages go: the control plane's Execute
// stream for a device runner, the agent's Report stream for a pod.
type messageSink interface {
	Send(*farosv1.RunMessage) error
}

// sender serialises messages onto the sink and numbers them.
type sender struct {
	mu     sync.Mutex
	stream messageSink
	seq    int64
}

func (s *sender) event(kind, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	// A send error means the control plane is gone; the run's context is
	// cancelled with it, which is what stops the work.
	_ = s.stream.Send(&farosv1.RunMessage{Seq: s.seq, Msg: &farosv1.RunMessage_Event{
		Event: &farosv1.RunEvent{Kind: kind, Text: text},
	}})
}

func (s *sender) result(res *farosv1.RunResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	return s.stream.Send(&farosv1.RunMessage{Seq: s.seq, Msg: &farosv1.RunMessage_Result{Result: res}})
}

// Execute checks out the pull request and runs the harness on it. Failures of
// the review itself are reported in the result, not as an RPC error, so the
// control plane can tell "the review failed" from "the runner went away".
func (s *service) Execute(job *farosv1.JobAssignment, stream grpc.ServerStreamingServer[farosv1.RunMessage]) error {
	return s.execute(stream.Context(), job, stream)
}

// RunJob reviews one job in this process and sends its messages to sink. It
// is what a pod started by a cluster agent runs. workDir must be writable and
// is used for the checkout.
func RunJob(ctx context.Context, workDir string, job *farosv1.JobAssignment, sink interface {
	Send(*farosv1.RunMessage) error
}) error {
	return (&service{workDir: workDir, pod: true}).execute(ctx, job, sink)
}

func (s *service) execute(parent context.Context, job *farosv1.JobAssignment, stream messageSink) error {
	if job.GetRunId() == "" {
		return status.Error(codes.InvalidArgument, "run_id is required")
	}
	timeout := time.Duration(job.GetTimeoutSeconds()) * time.Second
	if timeout <= 0 {
		timeout = defaultRunTimeout
	}
	if timeout > maxRunTimeout {
		timeout = maxRunTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	s.active.Add(1)
	defer s.active.Add(-1)

	out := &sender{stream: stream}
	res := &farosv1.RunResult{RunId: job.GetRunId()}
	// Nothing that leaves this process may contain the model secret: not the
	// log, not the review, not an error message. The harness holds the secret
	// while it reads untrusted code, so its output is scrubbed on the way out.
	scrub := redactor(job.GetModel().GetSecret())
	emit := func(kind, text string) { out.event(kind, scrub(text)) }
	// The review's own output goes to the control plane; the runner's log
	// only says that a review started and how it ended.
	started := time.Now()
	logEnd := func(msg string, args ...any) {
		if s.log != nil {
			s.log.Info(msg, append([]any{"run", job.GetRunId(), "took", time.Since(started).Round(time.Second)}, args...)...)
		}
	}
	if s.log != nil {
		s.log.Info("review started", "run", job.GetRunId(), "head", short(job.GetHeadSha()))
	}
	review, err := s.review(ctx, job, emit)
	switch {
	case err == nil:
		res.Summary = scrub(review.Summary)
		for i := range review.Findings {
			review.Findings[i].Body = scrub(review.Findings[i].Body)
			review.Findings[i].Suggestion = scrub(review.Findings[i].Suggestion)
		}
		res.Findings = toFindings(review.Findings)
		if review.Reply != nil {
			res.Reply = scrub(*review.Reply)
		}
		res.AfterMerge = scrub(review.AfterMerge)
		// review squashed it in or failed.
		res.SquashedSha = job.GetSquashSha()
		// Likewise: review cherry-picked it in or failed.
		res.PickedSha = job.GetPickSha()
		if review.Items != nil {
			res.Digest = &farosv1.DigestAnswer{Note: scrub(review.Note)}
			for _, l := range review.Items {
				res.Digest.Items = append(res.Digest.Items, &farosv1.DigestLine{Key: l.Key, Text: scrub(l.Text)})
			}
		}
		if len(review.Files) > 0 {
			res.Change = &farosv1.Change{
				CommitMessage:    scrub(review.CommitMessage),
				PullRequestTitle: scrub(review.PRTitle),
				PullRequestBody:  scrub(review.PRBody),
				Files:            review.Files,
			}
			// A file is not text to scrub. One that holds the secret is
			// not sent at all.
			if secret := job.GetModel().GetSecret(); len(secret) >= 8 {
				for _, f := range review.Files {
					if bytes.Contains(f.GetContent(), []byte(secret)) {
						res.Reply, res.Change = "", nil
						res.Error = "the change contains the model credential and was not sent"
					}
				}
			}
		}
	case ctx.Err() == context.DeadlineExceeded:
		res.Error = fmt.Sprintf("the review did not finish within %s", timeout)
	case ctx.Err() != nil:
		// Cancelled by the control plane; nobody is listening for a result.
		logEnd("review cancelled")
		return status.FromContextError(ctx.Err()).Err()
	default:
		res.Error = scrub(err.Error())
	}
	if res.Error != "" {
		emit("error", res.Error)
		logEnd("review failed", "error", res.Error)
	} else {
		logEnd("review finished", "findings", len(res.Findings), "kind", job.GetKind().String())
	}
	return out.result(res)
}

func (s *service) review(ctx context.Context, job *farosv1.JobAssignment, emit func(kind, text string)) (*reviewOutput, error) {
	name := job.GetHarness()
	if name == "" {
		name = HarnessClaudeCode
	}
	h, ok := harnesses[name]
	if !ok {
		return nil, fmt.Errorf("this runner does not support the %q harness", name)
	}
	if err := validateJob(job, s.allowLocalClone); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(s.workDir, 0o700); err != nil {
		return nil, fmt.Errorf("create work directory: %w", err)
	}
	// Each run gets its own directory, removed when the run ends, so parallel
	// runs and consecutive runs never see each other's files.
	dir, err := os.MkdirTemp(s.workDir, "run-")
	if err != nil {
		return nil, fmt.Errorf("create run directory: %w", err)
	}
	defer os.RemoveAll(dir)
	repo := filepath.Join(dir, "repo")

	if job.GetKind() == farosv1.JobKind_JOB_KIND_DIGEST {
		return s.digest(ctx, h, repo, job, emit)
	}
	emit("phase", "Checking out "+short(job.GetHeadSha()))
	if err := checkout(ctx, repo, job); err != nil {
		return nil, err
	}

	prompt := job.GetPrompt()
	if sq := job.GetSquashSha(); sq != "" {
		emit("phase", "Squashing "+short(sq)+" into "+short(job.GetHeadSha()))
		conflicts, err := squashIn(ctx, repo, sq)
		if err != nil {
			return nil, err
		}
		prompt += squashNote(sq, conflicts)
		if len(conflicts) > 0 {
			emit("phase", fmt.Sprintf("%d file(s) conflict", len(conflicts)))
		}
	}
	if pk := job.GetPickSha(); pk != "" {
		emit("phase", "Cherry-picking "+short(pk)+" onto "+short(job.GetHeadSha()))
		picked, err := cherryPickIn(ctx, repo, pk, job.GetPickHeadSha())
		if err != nil {
			return nil, err
		}
		prompt += pickNote(picked)
		if len(picked.Conflicts) > 0 {
			emit("phase", fmt.Sprintf("%d file(s) conflict", len(picked.Conflicts)))
		}
	}
	var readDirs []string
	if len(job.GetSkills()) > 0 {
		// Skills live beside the checkout, not inside it, so nothing in the
		// pull request can shadow or alter them.
		skillsDir := filepath.Join(dir, "skills")
		note, err := writeSkills(skillsDir, job.GetSkills())
		if err != nil {
			return nil, err
		}
		prompt += note
		readDirs = append(readDirs, skillsDir)
		emit("phase", fmt.Sprintf("Mounted %d skill(s)", len(job.GetSkills())))
	}

	followUp := job.GetKind() == farosv1.JobKind_JOB_KIND_FOLLOW_UP
	mayChange := followUp && job.GetMayChange()
	var before *snapshot
	if mayChange {
		if before, err = takeSnapshot(ctx, repo); err != nil {
			return nil, err
		}
	}
	var box *sandbox
	if job.GetDeepDive() {
		if problem := missingSandboxTools(runtime.GOOS, exec.LookPath); problem != "" {
			return nil, errors.New(problem)
		}
		if box, err = s.newSandbox(); err != nil {
			return nil, err
		}
		left := defaultRunTimeout
		if deadline, ok := ctx.Deadline(); ok {
			left = time.Until(deadline)
		}
		if followUp {
			prompt += followUpDeepDiveNote(job, left)
		} else {
			prompt += deepDiveNote(job, left)
		}
		prefetch(ctx, repo, box, emit)
		// The dependencies a build fetched are worth reading too.
		readDirs = append(readDirs, box.cacheDir)
		emit("phase", "Deep dive: the reviewer may build and test the pull request, in a sandbox")
	} else if mayChange {
		prompt += editOnlyNote
	} else {
		prompt += readOnlyNote
	}
	task := harnessTask{Dir: repo, Prompt: prompt, Schema: reviewSchema, ReadDirs: readDirs, Model: job.GetModel(), Box: box, MayEdit: mayChange,
		DenyRead: s.deniedReads(), Log: s.runLog(job)}

	if followUp {
		task.Schema = replySchema
		if mayChange {
			task.Schema = changeSchema
		}
		emit("phase", "Answering with "+name)
		answer, err := h.Review(ctx, task, emit)
		if err != nil {
			return nil, err
		}
		if answer.Reply == nil {
			return nil, errors.New("the harness did not return a reply")
		}
		// Only what was asked for is the answer; anything else the harness
		// added is dropped.
		reply := truncate(strings.TrimSpace(*answer.Reply), maxReply)
		out := &reviewOutput{Reply: &reply}
		if mayChange {
			out.AfterMerge = truncate(strings.TrimSpace(answer.AfterMerge), maxReply)
		}
		// Without a commit message the harness does not mean its edits to
		// be kept: a deep dive leaves scratch files behind all the time.
		if message := strings.TrimSpace(answer.CommitMessage); mayChange && message != "" {
			if out.Files, err = before.changes(ctx); err != nil {
				return nil, err
			}
			out.CommitMessage = truncate(message, maxCommitMessage)
			out.PRTitle = truncate(strings.TrimSpace(answer.PRTitle), maxPRTitle)
			out.PRBody = truncate(strings.TrimSpace(answer.PRBody), maxReply)
			emit("phase", fmt.Sprintf("Answer written, with a change to %d file(s)", len(out.Files)))
		} else {
			emit("phase", "Answer written")
		}
		return out, nil
	}
	emit("phase", "Reviewing with "+name)
	review, err := h.Review(ctx, task, emit)
	if err != nil {
		return nil, err
	}
	sanitize(review)
	review.Reply, review.CommitMessage, review.PRTitle, review.PRBody = nil, "", "", ""
	review.Items, review.Note = nil, ""
	emit("phase", fmt.Sprintf("Review finished with %d finding(s)", len(review.Findings)))
	return review, nil
}

// runLog is the runner's log for one run, or nil when the runner keeps none.
func (s *service) runLog(job *farosv1.JobAssignment) *slog.Logger {
	if s.log == nil {
		return nil
	}
	return s.log.With("run", job.GetRunId())
}

// digest runs the harness over an empty directory for a digest: the prompt
// carries the events, the answer is the lines to send.
func (s *service) digest(ctx context.Context, h harness, dir string, job *farosv1.JobAssignment, emit func(kind, text string)) (*reviewOutput, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create the digest directory: %w", err)
	}
	task := harnessTask{Dir: dir, Prompt: job.GetPrompt() + digestNote, Schema: digestSchema, Model: job.GetModel(),
		DenyRead: s.deniedReads(), Log: s.runLog(job)}
	emit("phase", "Writing the digest with "+job.GetHarness())
	answer, err := h.Review(ctx, task, emit)
	if err != nil {
		return nil, err
	}
	if answer.Items == nil {
		return nil, errors.New("the harness did not return a digest")
	}
	out := &reviewOutput{Items: []digestLine{}, Note: truncate(strings.TrimSpace(answer.Note), maxDigestNote)}
	for _, l := range answer.Items {
		text := strings.TrimSpace(l.Text)
		if l.Key == "" || text == "" {
			continue
		}
		out.Items = append(out.Items, digestLine{Key: l.Key, Text: truncate(text, maxDigestLine)})
		if len(out.Items) == maxDigestLines {
			break
		}
	}
	emit("phase", fmt.Sprintf("Digest written with %d line(s)", len(out.Items)))
	return out, nil
}

var skillDirRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// writeSkills writes skill files under root and returns the paragraph that
// tells the harness they exist. Names and paths are checked again here: the
// control plane validates them, but this is the process that writes to disk.
func writeSkills(root string, skills []*farosv1.SkillBundle) (string, error) {
	var note strings.Builder
	note.WriteString("\n\n## Reference material\n\nYour organization provided reference material for this review in " + root +
		". Read the SKILL.md of each entry that is relevant to the change before you review, and follow it:\n")
	for _, k := range skills {
		if !skillDirRE.MatchString(k.GetName()) {
			return "", fmt.Errorf("skill name %q is not valid", k.GetName())
		}
		base := filepath.Join(root, k.GetName())
		for _, f := range k.GetFiles() {
			rel := filepath.FromSlash(path.Clean(f.GetPath()))
			if rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("skill %s has an unsafe file path %q", k.GetName(), f.GetPath())
			}
			target := filepath.Join(base, rel)
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return "", fmt.Errorf("write skill %s: %w", k.GetName(), err)
			}
			if err := os.WriteFile(target, f.GetContent(), 0o600); err != nil {
				return "", fmt.Errorf("write skill %s: %w", k.GetName(), err)
			}
		}
		fmt.Fprintf(&note, "- %s (%s)", k.GetName(), filepath.Join(base, "SKILL.md"))
		if d := strings.TrimSpace(k.GetDescription()); d != "" {
			note.WriteString(": " + d)
		}
		note.WriteString("\n")
	}
	return note.String(), nil
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// validateJob rejects anything that could be read as a git option or reach
// somewhere other than the code provider.
// redactor returns a function that removes secret from text. Very short
// values are left alone: replacing them would mangle ordinary text, and the
// control plane does not accept secrets that short.
func redactor(secret string) func(string) string {
	if len(secret) < 8 {
		return func(s string) string { return s }
	}
	return func(s string) string { return strings.ReplaceAll(s, secret, "[redacted]") }
}

// validateModel checks the model access a job carries.
func validateModel(m *farosv1.ModelAccess) error {
	if m == nil {
		return nil
	}
	if m.GetKind() != "anthropic" {
		return fmt.Errorf("this runner does not support %q model credentials", m.GetKind())
	}
	if m.GetSecret() == "" {
		return errors.New("the job's model credential has no secret")
	}
	switch m.GetAuthScheme() {
	case "api_key", "bearer":
	case "oauth_token":
		if m.GetBaseUrl() != "" {
			return errors.New("a Claude subscription token cannot be used with a base URL")
		}
	default:
		return fmt.Errorf("unknown model auth scheme %q; this runner may be older than the server", m.GetAuthScheme())
	}
	if b := m.GetBaseUrl(); b != "" {
		u, err := url.Parse(b)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return errors.New("the job's model base URL is not an http(s) URL")
		}
	}
	// The model name becomes a command-line argument.
	if strings.HasPrefix(m.GetModel(), "-") || strings.ContainsAny(m.GetModel(), " \t\r\n") {
		return errors.New("the job's model name is not valid")
	}
	return nil
}

func validateJob(job *farosv1.JobAssignment, allowLocal bool) error {
	if err := validateModel(job.GetModel()); err != nil {
		return err
	}
	if strings.TrimSpace(job.GetPrompt()) == "" {
		return errors.New("the job has no prompt")
	}
	if job.GetKind() == farosv1.JobKind_JOB_KIND_DIGEST {
		// Nothing is cloned.
		if job.GetCloneUrl() != "" || job.GetGitToken() != "" {
			return errors.New("a digest job must not name a repository")
		}
		return nil
	}
	u, err := url.Parse(job.GetCloneUrl())
	if err != nil || u.Host == "" || u.Scheme != "https" || u.User != nil {
		if !(allowLocal && filepath.IsAbs(job.GetCloneUrl())) {
			return errors.New("clone URL must be an https URL without credentials")
		}
	}
	if !shaRE.MatchString(job.GetHeadSha()) || !shaRE.MatchString(job.GetBaseSha()) {
		return errors.New("head and base must be full commit SHAs")
	}
	if sq := job.GetSquashSha(); sq != "" {
		switch {
		case !shaRE.MatchString(sq):
			return errors.New("the commit to squash in must be a full commit SHA")
		case job.GetKind() != farosv1.JobKind_JOB_KIND_FOLLOW_UP || !job.GetMayChange():
			return errors.New("only a job that may change the code squashes a commit in")
		}
	}
	if pk := job.GetPickSha(); pk != "" {
		switch {
		case !shaRE.MatchString(pk):
			return errors.New("the commit to cherry-pick must be a full commit SHA")
		case job.GetPickHeadSha() != "" && !shaRE.MatchString(job.GetPickHeadSha()):
			return errors.New("the pull request's head to cherry-pick up to must be a full commit SHA")
		case job.GetKind() != farosv1.JobKind_JOB_KIND_FOLLOW_UP || !job.GetMayChange():
			return errors.New("only a job that may change the code cherry-picks a commit")
		case job.GetSquashSha() != "":
			return errors.New("a job squashes a commit in or cherry-picks one, not both")
		}
	} else if job.GetPickHeadSha() != "" {
		return errors.New("the pull request's head to cherry-pick up to needs a commit to cherry-pick")
	}
	if ref := job.GetHeadRef(); ref != "" && !refRE.MatchString(ref) {
		return errors.New("head ref is not a valid ref name")
	}
	return nil
}

// checkout fetches the pull request's commits and checks out its head.
//
// The token is handed to git through its environment for the fetch only. It
// is never written to the repository's config, so the harness, which runs
// next in this directory, cannot read it.
func checkout(ctx context.Context, repo string, job *farosv1.JobAssignment) error {
	git := func(auth bool, args ...string) error {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Env = append(os.Environ(),
			"GIT_TERMINAL_PROMPT=0",
			// Ignore the machine's git configuration: no credential helpers,
			// no url rewrites, no hooks from a template directory.
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_SYSTEM=/dev/null",
		)
		if auth && job.GetGitToken() != "" {
			basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + job.GetGitToken()))
			cmd.Env = append(cmd.Env,
				"GIT_CONFIG_COUNT=1",
				"GIT_CONFIG_KEY_0=http.extraHeader",
				"GIT_CONFIG_VALUE_0=Authorization: Basic "+basic,
			)
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			msg := strings.TrimSpace(stderr.String())
			if t := job.GetGitToken(); t != "" {
				msg = strings.ReplaceAll(msg, t, "***")
			}
			return fmt.Errorf("git %s failed: %s", args[0], lastLines(msg, 5))
		}
		return nil
	}

	if err := git(false, "init", "--quiet", repo); err != nil {
		return err
	}
	if err := git(false, "-C", repo, "remote", "add", "origin", job.GetCloneUrl()); err != nil {
		return err
	}
	// Fetch both commits by SHA: the pull request may have moved on since the
	// run was queued, and the review must be of the commit it was queued for.
	err := git(true, "-C", repo, "fetch", "--quiet", "--no-tags", "origin", job.GetHeadSha(), job.GetBaseSha())
	if err != nil && job.GetHeadRef() != "" && ctx.Err() == nil {
		// Some servers refuse fetching by SHA. Fall back to the refs.
		refs := []string{"+" + job.GetHeadRef() + ":refs/faros/head"}
		if base := job.GetBaseRef(); base != "" && refRE.MatchString("refs/heads/"+base) {
			refs = append(refs, "+refs/heads/"+base+":refs/faros/base")
		}
		err = git(true, append([]string{"-C", repo, "fetch", "--quiet", "--no-tags", "origin"}, refs...)...)
	}
	if err != nil {
		return err
	}
	if head := job.GetPickHeadSha(); head != "" && ctx.Err() == nil {
		// A backport reads the change from the pull request's own commits
		// when it can. The provider keeps them after the branch is gone,
		// but a server that refuses fetching by SHA has no ref for them:
		// then the change is read from the commit the pull request went
		// in as, which is fetched already. So this may fail.
		_ = git(true, "-C", repo, "fetch", "--quiet", "--no-tags", "origin", head)
	}
	if err := git(false, "-C", repo, "cat-file", "-e", job.GetBaseSha()+"^{commit}"); err != nil {
		return errors.New("the base commit is not available from the remote")
	}
	if err := git(false, "-C", repo, "checkout", "--quiet", "--detach", job.GetHeadSha()); err != nil {
		return errors.New("the head commit is no longer available; the pull request was probably updated")
	}
	return nil
}

// squashIn applies the changes of commit sha, as against where it and the
// checkout meet, to the files of the checkout, the way "git merge --squash"
// does, and commits nothing: HEAD stays where it is, so what the harness
// leaves differs from HEAD by the whole result. Where the two conflict the
// file carries git's conflict markers; those files are returned. The index
// is reset afterwards, so that files the commit adds read as new ones.
func squashIn(ctx context.Context, repo, sha string) ([]string, error) {
	// git wants an identity for a merge even when it commits nothing.
	ident := []string{"-c", "user.name=faros", "-c", "user.email=faros@invalid"}
	_, mergeErr := hardenedGit(ctx, repo, append(ident, "merge", "--squash", "--no-commit", "--quiet", sha)...)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	out, err := hardenedGit(ctx, repo, "diff", "--name-only", "--diff-filter=U", "-z")
	if err != nil {
		return nil, err
	}
	var conflicts []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			conflicts = append(conflicts, p)
		}
	}
	if mergeErr != nil && len(conflicts) == 0 {
		return nil, fmt.Errorf("could not squash %s into the checkout: %w", short(sha), mergeErr)
	}
	if _, err := hardenedGit(ctx, repo, "reset", "--quiet"); err != nil {
		return nil, err
	}
	return conflicts, nil
}

// picked is what cherryPickIn applied: the change between Base and Tip, and
// the files where it conflicts with the checkout.
type picked struct {
	// Sha is the commit the pull request went in as.
	Sha string
	// Base and Tip bound the change: Base^..Tip is what was applied. For a
	// merge commit they are its first parent and the commit itself; for a
	// squash or a rebase merge, where the pull request's own commits were
	// at hand, the commit they grew from and the pull request's head.
	Base, Tip string
	Conflicts []string
}

// cherryPickIn applies the change of a pull request that went in as sha to
// the files of the checkout, the way "git cherry-pick --no-commit" does,
// and commits nothing: HEAD stays where it is, so what the harness leaves
// differs from HEAD by the whole backport. Where the change conflicts the
// file carries git's conflict markers; those files are returned.
//
// Which change that is depends on how the pull request was merged. A merge
// commit brought the whole pull request: the change is what it merged, as
// against its first parent. A squash or a rebase merge is a commit of its
// own, with one parent, and for a rebase only the last of the pull
// request's commits: then the change is the pull request's own commits,
// from where they grew out of the base branch up to prHead, when prHead
// was fetched. Without it the one commit is cherry-picked, which is the
// whole change for a squash and the last commit for a rebase.
//
// Either way the change is applied as one: a commit is made, aside from
// any branch, with the tip's tree and the base as its parent, and that is
// cherry-picked, so that one three-way merge resolves it and the conflicts
// of several commits do not have to be taken one by one.
func cherryPickIn(ctx context.Context, repo, sha, prHead string) (*picked, error) {
	out, err := hardenedGit(ctx, repo, "rev-list", "--parents", "-n1", sha)
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		return nil, fmt.Errorf("commit %s has no parent to take its change against", short(sha))
	}
	parents := fields[1:]
	p := &picked{Sha: sha, Base: parents[0], Tip: sha}
	if len(parents) == 1 && prHead != "" && prHead != sha {
		if _, err := hardenedGit(ctx, repo, "cat-file", "-e", prHead+"^{commit}"); err == nil {
			base, err := hardenedGit(ctx, repo, "merge-base", sha, prHead)
			if mb := strings.TrimSpace(string(base)); err == nil && mb != "" && mb != prHead {
				p.Base, p.Tip = mb, prHead
			}
		}
	}
	// git wants an identity for a commit, even one on no branch.
	ident := []string{"-c", "user.name=faros", "-c", "user.email=faros@invalid"}
	commit, err := hardenedGit(ctx, repo, append(ident, "commit-tree", p.Tip+"^{tree}", "-p", p.Base, "-m", "the pull request's change")...)
	if err != nil {
		return nil, err
	}
	change := strings.TrimSpace(string(commit))
	_, pickErr := hardenedGit(ctx, repo, append(ident, "cherry-pick", "--no-commit", "--allow-empty", change)...)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	out, err = hardenedGit(ctx, repo, "diff", "--name-only", "--diff-filter=U", "-z")
	if err != nil {
		return nil, err
	}
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			p.Conflicts = append(p.Conflicts, f)
		}
	}
	if pickErr != nil && len(p.Conflicts) == 0 {
		return nil, fmt.Errorf("could not cherry-pick %s onto the checkout: %w", short(sha), pickErr)
	}
	if len(p.Conflicts) > 0 {
		// A conflict leaves the cherry-pick in progress. The files keep
		// their markers; only git's record of the operation goes.
		if _, err := hardenedGit(ctx, repo, "cherry-pick", "--quit"); err != nil {
			return nil, err
		}
	}
	if _, err := hardenedGit(ctx, repo, "reset", "--quiet"); err != nil {
		return nil, err
	}
	return p, nil
}

// pickNote tells the harness what cherryPickIn did.
func pickNote(p *picked) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n\n## The cherry-picked change\n\nBefore you started, the pull request's change was applied to the files of the checkout without a commit, as \"git cherry-pick --no-commit\" does. \"git status\" and \"git diff\" show it. ")
	if p.Tip == p.Sha {
		fmt.Fprintf(&b, "It is the change of commit %s against its first parent, %s: \"git diff %s %s\" shows it as it was.", p.Sha, p.Base, p.Base, p.Sha)
	} else {
		fmt.Fprintf(&b, "It is the pull request's own commits, %s..%s: \"git log --oneline %s..%s\" lists them and \"git diff %s %s\" shows the change as it was. (The pull request went in as %s, which is only its last commit, or all of them squashed.)",
			p.Base, p.Tip, p.Base, p.Tip, p.Base, p.Tip, p.Sha)
	}
	if len(p.Conflicts) == 0 {
		b.WriteString(" It applied without a conflict.\n")
		return b.String()
	}
	b.WriteString(" These files conflict and carry git's conflict markers (<<<<<<<, =======, >>>>>>>), which must all be resolved:\n\n")
	for i, f := range p.Conflicts {
		if i == 50 {
			fmt.Fprintf(&b, "- and %d more; search the checkout for <<<<<<<\n", len(p.Conflicts)-i)
			break
		}
		fmt.Fprintf(&b, "- %s\n", f)
	}
	return b.String()
}

// squashNote tells the harness what squashIn did.
func squashNote(sha string, conflicts []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n\n## The squashed commit\n\nBefore you started, the changes of %s were applied to the files of the checkout without a commit, as \"git merge --squash\" does. \"git status\" and \"git diff\" show them.", sha)
	if len(conflicts) == 0 {
		b.WriteString(" They applied without a conflict.\n")
		return b.String()
	}
	b.WriteString(" These files conflict and carry git's conflict markers (<<<<<<<, =======, >>>>>>>), which must all be resolved:\n\n")
	for i, p := range conflicts {
		if i == 50 {
			fmt.Fprintf(&b, "- and %d more; search the checkout for <<<<<<<\n", len(conflicts)-i)
			break
		}
		fmt.Fprintf(&b, "- %s\n", p)
	}
	return b.String()
}

func lastLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// sanitize bounds and normalises what a harness returned, since it is model
// output derived from untrusted code.
func sanitize(r *reviewOutput) {
	r.Summary = truncate(strings.TrimSpace(r.Summary), maxSummary)
	kept := r.Findings[:0]
	for _, f := range r.Findings {
		p := path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(f.Path)), "./"))
		if p == "." || p == "" || strings.HasPrefix(p, "../") || strings.HasPrefix(p, "/") || strings.TrimSpace(f.Body) == "" {
			continue
		}
		f.Path = p
		if f.StartLine < 1 {
			f.StartLine = 1
		}
		if f.EndLine < f.StartLine {
			f.EndLine = f.StartLine
		}
		f.Body = truncate(strings.TrimSpace(f.Body), maxFindingBody)
		f.Suggestion = truncate(f.Suggestion, maxFindingBody)
		kept = append(kept, f)
		if len(kept) == maxFindings {
			break
		}
	}
	r.Findings = kept
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "") + "…"
}

func toFindings(in []reviewFinding) []*farosv1.Finding {
	out := make([]*farosv1.Finding, 0, len(in))
	for _, f := range in {
		sev := farosv1.Finding_SEVERITY_INFO
		switch strings.ToLower(f.Severity) {
		case "error":
			sev = farosv1.Finding_SEVERITY_ERROR
		case "warning":
			sev = farosv1.Finding_SEVERITY_WARNING
		}
		out = append(out, &farosv1.Finding{
			Path: f.Path, StartLine: f.StartLine, EndLine: f.EndLine,
			Severity: sev, Body: f.Body, Suggestion: f.Suggestion,
		})
	}
	return out
}

// killGroup makes cancelling a command kill everything it started.
func killGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 5 * time.Second
}
