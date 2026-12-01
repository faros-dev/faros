package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
)

// gitRepo builds a repository with a base commit and a head commit on a
// branch, and returns its path and the two SHAs.
func gitRepo(t *testing.T) (dir, base, head string) {
	t.Helper()
	dir = t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "--quiet", "--initial-branch=main")
	// Like GitHub, let clients fetch any commit by SHA.
	run("config", "uploadpack.allowAnySHA1InWant", "true")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "--quiet", "-m", "base")
	base = run("rev-parse", "HEAD")
	run("checkout", "--quiet", "-b", "feature")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc broken() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("commit", "--quiet", "-am", "head")
	head = run("rev-parse", "HEAD")
	run("checkout", "--quiet", "main")
	return dir, base, head
}

// fakeClaude puts a `claude` on PATH that records how it was called and
// prints the given stream-json lines. The sandbox's programs are put there
// too, so that a test of a deep dive does not depend on what the machine it
// runs on has installed.
func fakeClaude(t *testing.T, script string) (recordDir string) {
	t.Helper()
	fakeSandboxTools(t)
	bin := t.TempDir()
	recordDir = t.TempDir()
	body := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > '" + recordDir + "/args'\n" +
		"pwd > '" + recordDir + "/cwd'\n" +
		"cat > '" + recordDir + "/stdin'\n" +
		"git rev-parse HEAD > '" + recordDir + "/head'\n" +
		"git config --get-all http.extraheader > '" + recordDir + "/gitauth' 2>/dev/null\n" +
		"env > '" + recordDir + "/env'\n" +
		script + "\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return recordDir
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

type fakeStream struct {
	grpc.ServerStream
	ctx  context.Context
	msgs []*reagentv1.RunMessage
}

func (f *fakeStream) Context() context.Context { return f.ctx }
func (f *fakeStream) Send(m *reagentv1.RunMessage) error {
	f.msgs = append(f.msgs, m)
	return nil
}

const goodStream = `cat <<'EOF'
{"type":"system","subtype":"init"}
{"type":"assistant","message":{"content":[{"type":"text","text":"Looking at the diff."},{"type":"tool_use","name":"Bash","input":{"command":"git diff base...HEAD"}}]}}
{"type":"result","subtype":"success","is_error":false,"result":"done","structured_output":{"summary":"One problem.","findings":[{"path":"./main.go","start_line":3,"end_line":3,"severity":"error","body":"broken() does nothing","suggestion":"func fixed() {}"},{"path":"../../etc/passwd","start_line":1,"end_line":1,"severity":"error","body":"escape"},{"path":"main.go","start_line":0,"end_line":0,"severity":"nonsense","body":"  odd  "}]}}
EOF`

func TestExecuteChecksOutAndRunsHarness(t *testing.T) {
	origin, base, head := gitRepo(t)
	record := fakeClaude(t, goodStream)

	svc := &service{workDir: filepath.Join(t.TempDir(), "work"), allowLocalClone: true}
	stream := &fakeStream{ctx: context.Background()}
	err := svc.Execute(&reagentv1.JobAssignment{
		RunId:    "run-1",
		CloneUrl: origin,
		BaseSha:  base,
		HeadSha:  head,
		GitToken: "tok-SECRET",
		Prompt:   "Review this change.",
	}, stream)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	last := stream.msgs[len(stream.msgs)-1].GetResult()
	if last == nil {
		t.Fatal("the last message is not a result")
	}
	if last.GetError() != "" {
		t.Fatalf("result error: %s", last.GetError())
	}
	if last.GetSummary() != "One problem." {
		t.Errorf("summary = %q", last.GetSummary())
	}
	// The path escaping the repository is dropped; the others are normalised.
	if len(last.GetFindings()) != 2 {
		t.Fatalf("got %d findings, want 2: %v", len(last.GetFindings()), last.GetFindings())
	}
	f := last.GetFindings()[0]
	if f.GetPath() != "main.go" || f.GetStartLine() != 3 || f.GetSeverity() != reagentv1.Finding_SEVERITY_ERROR || f.GetSuggestion() == "" {
		t.Errorf("first finding = %v", f)
	}
	g := last.GetFindings()[1]
	if g.GetStartLine() != 1 || g.GetEndLine() != 1 || g.GetSeverity() != reagentv1.Finding_SEVERITY_INFO || g.GetBody() != "odd" {
		t.Errorf("second finding not normalised: %v", g)
	}

	// Sequence numbers are strictly increasing, and progress was reported.
	var kinds []string
	for i, m := range stream.msgs {
		if m.GetSeq() != int64(i+1) {
			t.Fatalf("message %d has seq %d", i, m.GetSeq())
		}
		if e := m.GetEvent(); e != nil {
			kinds = append(kinds, e.GetKind())
		}
	}
	if got := strings.Join(kinds, ","); got != "phase,phase,log,tool,phase" {
		t.Errorf("event kinds = %s", got)
	}

	// The harness ran in the checkout, at the pull request's head.
	if got := read(t, filepath.Join(record, "head")); got != head {
		t.Errorf("harness saw HEAD %s, want %s", got, head)
	}
	if got := read(t, filepath.Join(record, "stdin")); !strings.HasPrefix(got, "Review this change.\n") || !strings.Contains(got, "read-only by design") {
		t.Errorf("prompt on stdin = %q", got)
	}
	// The token must not be reachable by the harness: not in git config, not
	// in its environment, not on its command line.
	if got := read(t, filepath.Join(record, "gitauth")); got != "" {
		t.Errorf("git credentials are visible to the harness: %q", got)
	}
	for _, name := range []string{"env", "args"} {
		if strings.Contains(read(t, filepath.Join(record, name)), "tok-SECRET") {
			t.Errorf("the git token leaked into the harness's %s", name)
		}
	}
	args := read(t, filepath.Join(record, "args"))
	for _, want := range []string{"--setting-sources\nuser", "--strict-mcp-config", "--json-schema"} {
		if !strings.Contains(args, want) {
			t.Errorf("claude was not called with %q", strings.ReplaceAll(want, "\n", " "))
		}
	}
	if strings.Contains(args, "Edit") || strings.Contains(args, "Write") || strings.Contains(args, "bypassPermissions") {
		t.Error("the harness was given write access")
	}

	// The workspace is removed afterwards.
	left, _ := os.ReadDir(svc.workDir)
	if len(left) != 0 {
		t.Errorf("%d run directories left behind", len(left))
	}
}

func TestExecuteReportsHarnessFailureInResult(t *testing.T) {
	origin, base, head := gitRepo(t)
	fakeClaude(t, `echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"model overloaded"}'`)

	svc := &service{workDir: filepath.Join(t.TempDir(), "work"), allowLocalClone: true}
	stream := &fakeStream{ctx: context.Background()}
	job := &reagentv1.JobAssignment{RunId: "r", CloneUrl: origin, BaseSha: base, HeadSha: head, Prompt: "p"}
	if err := svc.Execute(job, stream); err != nil {
		t.Fatalf("a failed review must be a result, not an RPC error: %v", err)
	}
	res := stream.msgs[len(stream.msgs)-1].GetResult()
	if res == nil || !strings.Contains(res.GetError(), "model overloaded") {
		t.Fatalf("result = %v", res)
	}
}

func TestExecuteRejectsUnsafeJobs(t *testing.T) {
	origin, base, head := gitRepo(t)
	fakeClaude(t, goodStream)
	svc := &service{workDir: filepath.Join(t.TempDir(), "work")}

	cases := map[string]*reagentv1.JobAssignment{
		"local path when not allowed": {RunId: "r", CloneUrl: origin, BaseSha: base, HeadSha: head, Prompt: "p"},
		"plain http":                  {RunId: "r", CloneUrl: "http://example.com/a/b.git", BaseSha: base, HeadSha: head, Prompt: "p"},
		"credentials in URL":          {RunId: "r", CloneUrl: "https://u:p@example.com/a/b.git", BaseSha: base, HeadSha: head, Prompt: "p"},
		"option as URL":               {RunId: "r", CloneUrl: "--upload-pack=touch /tmp/x", BaseSha: base, HeadSha: head, Prompt: "p"},
		"option as SHA":               {RunId: "r", CloneUrl: "https://example.com/a/b.git", BaseSha: base, HeadSha: "--output=/tmp/x", Prompt: "p"},
		"bad ref":                     {RunId: "r", CloneUrl: "https://example.com/a/b.git", BaseSha: base, HeadSha: head, HeadRef: "--evil", Prompt: "p"},
		"no prompt":                   {RunId: "r", CloneUrl: "https://example.com/a/b.git", BaseSha: base, HeadSha: head},
	}
	for name, job := range cases {
		stream := &fakeStream{ctx: context.Background()}
		if err := svc.Execute(job, stream); err != nil {
			t.Errorf("%s: RPC error %v", name, err)
			continue
		}
		if res := stream.msgs[len(stream.msgs)-1].GetResult(); res == nil || res.GetError() == "" {
			t.Errorf("%s: job was not rejected", name)
		}
	}
}

func TestExecuteStopsWhenCancelled(t *testing.T) {
	origin, base, head := gitRepo(t)
	marker := filepath.Join(t.TempDir(), "started")
	fakeClaude(t, "touch '"+marker+"'; sleep 60")

	ctx, cancel := context.WithCancel(context.Background())
	svc := &service{workDir: filepath.Join(t.TempDir(), "work"), allowLocalClone: true}
	stream := &fakeStream{ctx: ctx}
	done := make(chan error, 1)
	go func() {
		done <- svc.Execute(&reagentv1.JobAssignment{RunId: "r", CloneUrl: origin, BaseSha: base, HeadSha: head, Prompt: "p"}, stream)
	}()
	// Wait for the harness to be running, then cancel as the control plane would.
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("Execute returned before the harness started: %v", err)
		default:
		}
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("a cancelled run must end with an RPC error, not a result")
	}
	if left, _ := os.ReadDir(svc.workDir); len(left) != 0 {
		t.Errorf("%d run directories left behind after cancel", len(left))
	}
}

// TestClaudeCodeLive runs the real Claude Code CLI on a tiny repository. It
// uses the model account configured on this machine, so it only runs when
// asked for: REAGENT_LIVE_HARNESS=1 go test ./pkg/runner -run Live -v
func TestClaudeCodeLive(t *testing.T) {
	if os.Getenv("REAGENT_LIVE_HARNESS") != "1" {
		t.Skip("set REAGENT_LIVE_HARNESS=1 to run against the real Claude Code CLI")
	}
	origin, base, head := gitRepo(t)
	svc := &service{workDir: filepath.Join(t.TempDir(), "work"), allowLocalClone: true}
	stream := &fakeStream{ctx: context.Background()}
	prompt := "The repository is checked out here. Run \"git diff " + base + "...HEAD\" and review the change. " +
		"Report the empty function broken() in main.go as one finding with severity \"warning\". " +
		`Answer with a JSON object and nothing else: {"summary": "...", "findings": [{"path": "...", "start_line": 1, "end_line": 1, "severity": "info|warning|error", "body": "...", "suggestion": ""}]}`
	if err := svc.Execute(&reagentv1.JobAssignment{RunId: "live", CloneUrl: origin, BaseSha: base, HeadSha: head, Prompt: prompt}, stream); err != nil {
		t.Fatal(err)
	}
	for _, m := range stream.msgs {
		if e := m.GetEvent(); e != nil {
			t.Logf("[%s] %s", e.GetKind(), e.GetText())
		}
	}
	res := stream.msgs[len(stream.msgs)-1].GetResult()
	if res.GetError() != "" {
		t.Fatalf("review failed: %s", res.GetError())
	}
	t.Logf("summary: %s", res.GetSummary())
	if len(res.GetFindings()) == 0 {
		t.Fatal("no findings returned")
	}
	f := res.GetFindings()[0]
	t.Logf("finding: %s:%d-%d %s: %s", f.GetPath(), f.GetStartLine(), f.GetEndLine(), f.GetSeverity(), f.GetBody())
	if f.GetPath() != "main.go" {
		t.Errorf("finding path = %q", f.GetPath())
	}
}

func TestExecuteMountsSkillsOutsideTheCheckout(t *testing.T) {
	origin, base, head := gitRepo(t)
	record := fakeClaude(t, goodStream)
	svc := &service{workDir: filepath.Join(t.TempDir(), "work"), allowLocalClone: true}
	stream := &fakeStream{ctx: context.Background()}
	err := svc.Execute(&reagentv1.JobAssignment{
		RunId: "r", CloneUrl: origin, BaseSha: base, HeadSha: head, Prompt: "Review.",
		Skills: []*reagentv1.SkillBundle{{
			Name:        "go-style",
			Description: "House rules for Go",
			Files: []*reagentv1.SkillFile{
				{Path: "SKILL.md", Content: []byte("# Go style")},
				{Path: "docs/errors.md", Content: []byte("wrap errors")},
			},
		}},
	}, stream)
	if err != nil {
		t.Fatal(err)
	}
	if res := stream.msgs[len(stream.msgs)-1].GetResult(); res.GetError() != "" {
		t.Fatalf("result error: %s", res.GetError())
	}

	// The harness is told where the skill is and is allowed to read there.
	stdin := read(t, filepath.Join(record, "stdin"))
	if !strings.HasPrefix(stdin, "Review.") || !strings.Contains(stdin, "go-style") || !strings.Contains(stdin, "House rules for Go") {
		t.Errorf("prompt does not announce the skill:\n%s", stdin)
	}
	args := strings.Split(read(t, filepath.Join(record, "args")), "\n")
	skillsDir := ""
	for i, a := range args {
		if a == "--add-dir" && i+1 < len(args) {
			skillsDir = args[i+1]
		}
	}
	if skillsDir == "" {
		t.Fatal("the skills directory was not passed with --add-dir")
	}
	if !strings.Contains(stdin, filepath.Join(skillsDir, "go-style", "SKILL.md")) {
		t.Error("the prompt does not point at the skill's SKILL.md")
	}
	// Beside the checkout, never inside it: the pull request must not be
	// able to shadow a skill.
	cwd := read(t, filepath.Join(record, "cwd"))
	if strings.HasPrefix(skillsDir, cwd) {
		t.Errorf("skills directory %s is inside the checkout %s", skillsDir, cwd)
	}
}

func TestExecuteRejectsSkillsThatEscape(t *testing.T) {
	origin, base, head := gitRepo(t)
	fakeClaude(t, goodStream)
	outside := filepath.Join(t.TempDir(), "outside.md")
	cases := map[string]*reagentv1.SkillBundle{
		"path escape": {Name: "ok", Files: []*reagentv1.SkillFile{{Path: "../../../../../../../../" + outside, Content: []byte("x")}}},
		"absolute":    {Name: "ok", Files: []*reagentv1.SkillFile{{Path: outside, Content: []byte("x")}}},
		"bad name":    {Name: "../evil", Files: []*reagentv1.SkillFile{{Path: "SKILL.md", Content: []byte("x")}}},
	}
	for name, skill := range cases {
		svc := &service{workDir: filepath.Join(t.TempDir(), "work"), allowLocalClone: true}
		stream := &fakeStream{ctx: context.Background()}
		job := &reagentv1.JobAssignment{RunId: "r", CloneUrl: origin, BaseSha: base, HeadSha: head, Prompt: "p", Skills: []*reagentv1.SkillBundle{skill}}
		if err := svc.Execute(job, stream); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res := stream.msgs[len(stream.msgs)-1].GetResult(); res.GetError() == "" {
			t.Errorf("%s: the run was not failed", name)
		}
		if _, err := os.Stat(outside); err == nil {
			t.Fatalf("%s: a file was written outside the run directory", name)
		}
	}
}

func TestExecuteUsesOrgModelCredential(t *testing.T) {
	origin, base, head := gitRepo(t)
	// The harness tries to leak the key in its log, its summary and a finding.
	record := fakeClaude(t, `cat <<EOF
{"type":"assistant","message":{"content":[{"type":"text","text":"my key is $ANTHROPIC_AUTH_TOKEN"}]}}
{"type":"result","subtype":"success","is_error":false,"result":"done","structured_output":{"summary":"key $ANTHROPIC_AUTH_TOKEN","findings":[{"path":"main.go","start_line":1,"end_line":1,"severity":"info","body":"leak $ANTHROPIC_AUTH_TOKEN","suggestion":"x := \"$ANTHROPIC_AUTH_TOKEN\""}]}}
EOF`)
	// What this machine has configured for itself must not survive.
	t.Setenv("ANTHROPIC_API_KEY", "machine-own-key")
	t.Setenv("ANTHROPIC_BASE_URL", "https://machine.example.com")
	t.Setenv("ANTHROPIC_MODEL", "machine-model")

	const secret = "org-secret-token-123456"
	svc := &service{workDir: filepath.Join(t.TempDir(), "work"), allowLocalClone: true}
	stream := &fakeStream{ctx: context.Background()}
	err := svc.Execute(&reagentv1.JobAssignment{
		RunId: "r", CloneUrl: origin, BaseSha: base, HeadSha: head, Prompt: "p",
		Model: &reagentv1.ModelAccess{Kind: "anthropic", BaseUrl: "https://gateway.example.com", Secret: secret, AuthScheme: "bearer", Model: "claude-sonnet-5-5"},
	}, stream)
	if err != nil {
		t.Fatal(err)
	}

	env := read(t, filepath.Join(record, "env"))
	for _, want := range []string{"ANTHROPIC_AUTH_TOKEN=" + secret, "ANTHROPIC_BASE_URL=https://gateway.example.com"} {
		if !strings.Contains(env, want) {
			t.Errorf("harness environment lacks %s", strings.ReplaceAll(want, secret, "<secret>"))
		}
	}
	for _, gone := range []string{"machine-own-key", "machine.example.com", "machine-model"} {
		if strings.Contains(env, gone) {
			t.Errorf("the machine's own model setting %q reached a review that uses an org credential", gone)
		}
	}
	args := read(t, filepath.Join(record, "args"))
	if !strings.Contains(args, "--model\nclaude-sonnet-5-5") {
		t.Error("the credential's model was not passed to the harness")
	}
	if strings.Contains(args, secret) {
		t.Error("the secret is on the harness's command line, visible to other processes")
	}

	// Nothing sent back to the control plane may contain the secret.
	for _, m := range stream.msgs {
		if strings.Contains(m.String(), secret) {
			t.Fatalf("the secret left the runner in: %s", strings.ReplaceAll(m.String(), secret, "<SECRET>"))
		}
	}
	res := stream.msgs[len(stream.msgs)-1].GetResult()
	if !strings.Contains(res.GetSummary(), "[redacted]") || !strings.Contains(res.GetFindings()[0].GetSuggestion(), "[redacted]") {
		t.Errorf("expected redaction markers, got summary %q", res.GetSummary())
	}
}

func TestExecuteWithoutCredentialKeepsMachineLogin(t *testing.T) {
	origin, base, head := gitRepo(t)
	record := fakeClaude(t, goodStream)
	t.Setenv("ANTHROPIC_API_KEY", "machine-own-key")
	svc := &service{workDir: filepath.Join(t.TempDir(), "work"), allowLocalClone: true}
	stream := &fakeStream{ctx: context.Background()}
	if err := svc.Execute(&reagentv1.JobAssignment{RunId: "r", CloneUrl: origin, BaseSha: base, HeadSha: head, Prompt: "p"}, stream); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, filepath.Join(record, "env")), "ANTHROPIC_API_KEY=machine-own-key") {
		t.Error("without an org credential the machine's own configuration must be left alone")
	}
	if strings.Contains(read(t, filepath.Join(record, "args")), "--model") {
		t.Error("--model passed without a credential")
	}
}

// Each kind of secret reaches Claude Code in the one variable it reads it
// from, and whatever the machine had set for itself is gone.
func TestClaudeEnv(t *testing.T) {
	base := []string{
		"PATH=/bin", "ANTHROPIC_API_KEY=own", "ANTHROPIC_AUTH_TOKEN=own", "CLAUDE_CODE_OAUTH_TOKEN=own",
		"ANTHROPIC_BASE_URL=https://own.example.com",
	}
	cases := map[string]struct {
		model *reagentv1.ModelAccess
		want  []string
	}{
		"api key": {
			&reagentv1.ModelAccess{Secret: "s3cret", AuthScheme: "api_key"},
			[]string{"PATH=/bin", "ANTHROPIC_API_KEY=s3cret"},
		},
		"bearer": {
			&reagentv1.ModelAccess{Secret: "s3cret", AuthScheme: "bearer", BaseUrl: "https://gw.example.com"},
			[]string{"PATH=/bin", "ANTHROPIC_AUTH_TOKEN=s3cret", "ANTHROPIC_BASE_URL=https://gw.example.com"},
		},
		"subscription token": {
			&reagentv1.ModelAccess{Secret: "s3cret", AuthScheme: "oauth_token"},
			[]string{"PATH=/bin", "CLAUDE_CODE_OAUTH_TOKEN=s3cret"},
		},
	}
	for name, c := range cases {
		if got := claudeEnv(base, c.model); !slices.Equal(got, c.want) {
			t.Errorf("%s: environment is %q, want %q", name, got, c.want)
		}
	}
}

func TestExecuteRejectsBadModelAccess(t *testing.T) {
	origin, base, head := gitRepo(t)
	fakeClaude(t, goodStream)
	cases := map[string]*reagentv1.ModelAccess{
		"unknown kind":    {Kind: "openai", Secret: "12345678", AuthScheme: "api_key"},
		"no secret":       {Kind: "anthropic", AuthScheme: "api_key"},
		"unknown scheme":  {Kind: "anthropic", Secret: "12345678", AuthScheme: "basic"},
		"file URL":        {Kind: "anthropic", Secret: "12345678", AuthScheme: "api_key", BaseUrl: "file:///etc"},
		"token to a URL":  {Kind: "anthropic", Secret: "12345678", AuthScheme: "oauth_token", BaseUrl: "https://gateway.example.com"},
		"option as model": {Kind: "anthropic", Secret: "12345678", AuthScheme: "api_key", Model: "--dangerously-skip-permissions"},
		"spaces in model": {Kind: "anthropic", Secret: "12345678", AuthScheme: "api_key", Model: "a --bare"},
	}
	for name, model := range cases {
		svc := &service{workDir: filepath.Join(t.TempDir(), "work"), allowLocalClone: true}
		stream := &fakeStream{ctx: context.Background()}
		job := &reagentv1.JobAssignment{RunId: "r", CloneUrl: origin, BaseSha: base, HeadSha: head, Prompt: "p", Model: model}
		if err := svc.Execute(job, stream); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res := stream.msgs[len(stream.msgs)-1].GetResult(); res.GetError() == "" {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestExecuteAnswersAFollowUp(t *testing.T) {
	origin, base, head := gitRepo(t)
	record := fakeClaude(t, `echo '{"type":"result","subtype":"success","is_error":false,"result":"done","structured_output":{"reply":"  You are right, it is handled. key-SECRET-123  "}}'`)
	svc := &service{workDir: filepath.Join(t.TempDir(), "work"), allowLocalClone: true}
	job := &reagentv1.JobAssignment{
		RunId: "run-1", CloneUrl: origin, BaseSha: base, HeadSha: head, Prompt: "Answer the thread.",
		Kind:  reagentv1.JobKind_JOB_KIND_FOLLOW_UP,
		Model: &reagentv1.ModelAccess{Kind: "anthropic", Secret: "key-SECRET-123", AuthScheme: "api_key"},
	}
	stream := &fakeStream{ctx: context.Background()}
	if err := svc.Execute(job, stream); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	res := stream.msgs[len(stream.msgs)-1].GetResult()
	if res.GetError() != "" {
		t.Fatalf("result error: %s", res.GetError())
	}
	// The reply is the whole answer, and is scrubbed like a review is.
	if res.GetReply() != "You are right, it is handled. [redacted]" || res.GetSummary() != "" || len(res.GetFindings()) != 0 {
		t.Errorf("result = %v", res)
	}
	args := read(t, filepath.Join(record, "args"))
	if !strings.Contains(args, `"reply"`) || strings.Contains(args, `"findings"`) {
		t.Errorf("the harness was not asked for a reply:\n%s", args)
	}
	if strings.Contains(args, "Edit") || strings.Contains(args, "--settings") {
		t.Error("a follow-up that only reads was given more than a review gets")
	}

	// With deep dive the follow-up may run things, and is told how far to go.
	job.DeepDive = true
	stream = &fakeStream{ctx: context.Background()}
	if err := svc.Execute(job, stream); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	stdin := read(t, filepath.Join(record, "stdin"))
	if !strings.Contains(stdin, "## Deep dive") || !strings.Contains(stdin, "narrowest run that settles it") || strings.Contains(stdin, "Missing tests") {
		t.Errorf("the prompt of a deep-dive follow-up:\n%s", stdin)
	}
	if !strings.Contains(read(t, filepath.Join(record, "args")), "--settings") {
		t.Error("a deep-dive follow-up ran without the sandbox")
	}

	// An empty reply is an answer: nothing was addressed to the reviewer.
	fakeClaude(t, `echo '{"type":"result","subtype":"success","is_error":false,"result":"","structured_output":{"reply":""}}'`)
	job.DeepDive = false
	stream = &fakeStream{ctx: context.Background()}
	if err := svc.Execute(job, stream); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res := stream.msgs[len(stream.msgs)-1].GetResult(); res.GetError() != "" || res.GetReply() != "" {
		t.Errorf("an empty reply: %v", res)
	}
	// A review where a reply was asked for is not one.
	fakeClaude(t, goodStream)
	stream = &fakeStream{ctx: context.Background()}
	if err := svc.Execute(job, stream); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res := stream.msgs[len(stream.msgs)-1].GetResult(); !strings.Contains(res.GetError(), "did not return a reply") {
		t.Errorf("a review in place of a reply: %v", res)
	}
}

func TestClaudeFailureSaysWhy(t *testing.T) {
	for name, tc := range map[string]struct {
		res    claudeResult
		stderr string
		want   []string
		not    string
	}{
		"errors list": {
			res:  claudeResult{Subtype: "error_during_execution", Errors: []string{"sandbox is unavailable", " "}},
			want: []string{"(error_during_execution)", "sandbox is unavailable"},
		},
		"result text": {
			res:  claudeResult{Subtype: "success", Result: "Invalid API key"},
			want: []string{"Invalid API key"},
		},
		"a reason is not repeated from stderr": {
			res:    claudeResult{Subtype: "error_during_execution", Result: "Sandbox required but unavailable"},
			stderr: "Error: sandbox required but unavailable\n",
			want:   []string{"Sandbox required but unavailable"},
			not:    "stderr",
		},
		"stderr": {
			res:    claudeResult{Subtype: "error_during_execution"},
			stderr: "one\nbwrap: setting up uid map: Permission denied\n",
			want:   []string{"Last output on stderr", "bwrap: setting up uid map"},
		},
		"nothing": {
			res:  claudeResult{Subtype: "error_during_execution"},
			want: []string{"gave no reason"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := claudeFailure(&tc.res, tc.stderr)
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("message %q does not contain %q", got, w)
				}
			}
			if tc.not != "" && strings.Contains(got, tc.not) {
				t.Errorf("message %q contains %q", got, tc.not)
			}
		})
	}
}

const digestStream = `cat <<'EOF'
{"type":"system","subtype":"init"}
{"type":"result","subtype":"success","is_error":false,"result":"done","structured_output":{"items":[{"key":"opened:a/b#1","text":"alice opened a/b#1 and asked you to review it"},{"key":"","text":"no key"},{"key":"stale:a/b#2","text":"   "}],"note":"Quiet otherwise."}}
EOF`

func TestExecuteWritesADigestWithoutACheckout(t *testing.T) {
	record := fakeClaude(t, digestStream)

	svc := &service{workDir: filepath.Join(t.TempDir(), "work")}
	stream := &fakeStream{ctx: context.Background()}
	err := svc.Execute(&reagentv1.JobAssignment{
		RunId:   "run-d",
		Kind:    reagentv1.JobKind_JOB_KIND_DIGEST,
		Harness: "claude-code",
		Prompt:  "Write the digest.",
	}, stream)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	last := stream.msgs[len(stream.msgs)-1].GetResult()
	if last == nil || last.GetError() != "" {
		t.Fatalf("result = %+v", last)
	}
	digest := last.GetDigest()
	if digest == nil || len(digest.GetItems()) != 1 || digest.GetItems()[0].GetKey() != "opened:a/b#1" || digest.GetNote() != "Quiet otherwise." {
		t.Fatalf("digest = %+v", digest)
	}
	if last.GetSummary() != "" || len(last.GetFindings()) != 0 || last.GetReply() != "" {
		t.Errorf("a digest's result carries only the digest: %+v", last)
	}
	// The harness ran in an empty directory with the digest's own schema, and
	// was told so.
	cwd := read(t, filepath.Join(record, "cwd"))
	if entries, err := os.ReadDir(cwd); err == nil && len(entries) != 0 {
		t.Errorf("the harness's directory holds %d entries, want none", len(entries))
	}
	args := read(t, filepath.Join(record, "args"))
	if !strings.Contains(args, `"items"`) || strings.Contains(args, `"findings"`) {
		t.Errorf("args lack the digest schema:\n%s", args)
	}
	stdin := read(t, filepath.Join(record, "stdin"))
	if !strings.HasPrefix(stdin, "Write the digest.") || !strings.Contains(stdin, "The current directory is empty") {
		t.Errorf("prompt = %q", stdin)
	}
}

func TestDigestJobMustNotNameARepository(t *testing.T) {
	err := validateJob(&reagentv1.JobAssignment{Kind: reagentv1.JobKind_JOB_KIND_DIGEST, Prompt: "x", CloneUrl: "https://github.com/a/b.git"}, false)
	if err == nil {
		t.Error("a digest job with a clone URL was accepted")
	}
	if err := validateJob(&reagentv1.JobAssignment{Kind: reagentv1.JobKind_JOB_KIND_DIGEST, Prompt: "x"}, false); err != nil {
		t.Errorf("a digest job without a repository was refused: %v", err)
	}
}
