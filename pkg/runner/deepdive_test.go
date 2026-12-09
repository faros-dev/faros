package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
)

// fakeSandboxTools puts the sandbox's programs on PATH, for machines that do
// not have them: a deep dive is refused without.
func fakeSandboxTools(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	for _, tools := range sandboxTools {
		for _, tool := range tools {
			if err := os.WriteFile(filepath.Join(bin, tool), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestMissingSandboxTools(t *testing.T) {
	have := func(tools ...string) func(string) (string, error) {
		return func(name string) (string, error) {
			for _, tool := range tools {
				if tool == name {
					return "/usr/bin/" + name, nil
				}
			}
			return "", exec.ErrNotFound
		}
	}
	for _, tc := range []struct {
		goos string
		look func(string) (string, error)
		want string
	}{
		{"linux", have("bwrap", "socat"), ""},
		{"linux", have("bwrap"), "Deep dive needs socat on this runner. Install it (sudo apt install socat) or switch deep dive off for the runner."},
		{"linux", have(), "Deep dive needs bwrap and socat on this runner. Install it (sudo apt install bubblewrap socat) or switch deep dive off for the runner."},
		{"darwin", have(), ""},
	} {
		if got := missingSandboxTools(tc.goos, tc.look); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.goos, got, tc.want)
		}
	}
}

func TestDeepDiveRunsTheHarnessSandboxed(t *testing.T) {
	origin, base, head := gitRepo(t)
	record := fakeClaude(t, goodStream)
	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(state, "runner.json"), []byte("credential"), 0o600); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(state, "work")
	svc := &service{workDir: work, allowLocalClone: true}
	stream := &fakeStream{ctx: context.Background()}
	if err := svc.Execute(&farosv1.JobAssignment{
		RunId: "run-1", CloneUrl: origin, BaseSha: base, HeadSha: head, Prompt: "Review this change.", DeepDive: true,
	}, stream); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res := stream.msgs[len(stream.msgs)-1].GetResult(); res.GetError() != "" {
		t.Fatalf("result error: %s", res.GetError())
	}

	stdin := read(t, filepath.Join(record, "stdin"))
	if !strings.Contains(stdin, "## Deep dive") || !strings.Contains(stdin, base) || strings.Contains(stdin, "read-only by design") {
		t.Errorf("the prompt does not describe a deep dive:\n%s", stdin)
	}

	args := strings.Split(read(t, filepath.Join(record, "args")), "\n")
	var settings string
	for i, a := range args {
		if a == "--settings" && i+1 < len(args) {
			settings = args[i+1]
		}
	}
	var got struct {
		Sandbox struct {
			Enabled                  bool
			AutoAllowBashIfSandboxed bool
			AllowUnsandboxedCommands *bool
			FailIfUnavailable        bool
			Filesystem               struct{ AllowWrite, DenyRead []string }
			Network                  struct {
				AllowedDomains  []string
				StrictAllowlist bool
			}
		}
	}
	if err := json.Unmarshal([]byte(settings), &got); err != nil {
		t.Fatalf("--settings is not JSON: %v: %q", err, settings)
	}
	box := got.Sandbox
	if !box.Enabled || !box.AutoAllowBashIfSandboxed || !box.FailIfUnavailable || !box.Network.StrictAllowlist ||
		box.AllowUnsandboxedCommands == nil || *box.AllowUnsandboxedCommands {
		t.Errorf("the sandbox is not strict: %s", settings)
	}
	if len(box.Filesystem.AllowWrite) != 1 || box.Filesystem.AllowWrite[0] != filepath.Join(work, "cache") {
		t.Errorf("writable outside the checkout: %v", box.Filesystem.AllowWrite)
	}
	denied := strings.Join(box.Filesystem.DenyRead, "\n")
	home, _ := os.UserHomeDir()
	for _, want := range []string{filepath.Join(state, "runner.json"), filepath.Join(home, ".ssh"), filepath.Join(home, ".aws")} {
		if !strings.Contains(denied+"\n", want+"\n") {
			t.Errorf("%s may be read", want)
		}
	}
	if strings.Contains(denied+"\n", work+"\n") {
		t.Error("the work directory may not be read")
	}
	for _, d := range box.Network.AllowedDomains {
		if strings.Contains(d, "github") {
			t.Errorf("a code host is reachable: %s", d)
		}
	}
}

func TestReadOnlyReviewGetsNoSandboxSettings(t *testing.T) {
	for _, a := range claudeArgs(reviewSchema, "", "", nil) {
		if a == "--settings" {
			t.Error("a review that only reads was given sandbox settings")
		}
	}
}

// The harness's own file tools run outside the sandbox, with the runner
// user's Claude Code settings, which may allow reading the whole home
// directory. So nothing but the checkout is granted, and the places where
// credentials live are denied outright, deep dive or not.
func TestFileToolsAreConfinedToTheCheckout(t *testing.T) {
	origin, base, head := gitRepo(t)
	record := fakeClaude(t, goodStream)
	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(state, "runner.json"), []byte("credential"), 0o600); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(state, "work")
	for _, deepDive := range []bool{false, true} {
		svc := &service{workDir: work, allowLocalClone: true}
		stream := &fakeStream{ctx: context.Background()}
		if err := svc.Execute(&farosv1.JobAssignment{
			RunId: "run-1", CloneUrl: origin, BaseSha: base, HeadSha: head, Prompt: "Review this change.", DeepDive: deepDive,
		}, stream); err != nil {
			t.Fatalf("deep dive %v: Execute: %v", deepDive, err)
		}
		if res := stream.msgs[len(stream.msgs)-1].GetResult(); res.GetError() != "" {
			t.Fatalf("deep dive %v: result error: %s", deepDive, res.GetError())
		}
		args := strings.Split(read(t, filepath.Join(record, "args")), "\n")
		joined := "\n" + strings.Join(args, "\n") + "\n"

		for _, bare := range []string{"Read", "Grep", "Glob"} {
			if strings.Contains(joined, "\n"+bare+"\n") {
				t.Errorf("deep dive %v: %s is allowed everywhere", deepDive, bare)
			}
		}
		if !strings.Contains(joined, "\n--permission-prompts\nnone\n") {
			t.Errorf("deep dive %v: a call that needs approval would wait for an answer", deepDive)
		}
		home, _ := os.UserHomeDir()
		for _, p := range []string{filepath.Join(home, ".ssh"), filepath.Join(home, "Documents"), filepath.Join(state, "runner.json")} {
			if !strings.Contains(joined, "\nRead(/"+p+")\n") || !strings.Contains(joined, "\nRead(/"+p+"/**)\n") {
				t.Errorf("deep dive %v: %s may be read", deepDive, p)
			}
		}
		if strings.Contains(joined, "Read(/"+work+")") {
			t.Errorf("deep dive %v: the work directory is denied", deepDive)
		}
		// Deny rules come after the flag that makes them rules.
		if i := strings.Index(joined, "\n--disallowedTools\n"); i < 0 || strings.Index(joined, "\nRead(/") < i {
			t.Errorf("deep dive %v: the Read rules are not deny rules:\n%s", deepDive, joined)
		}
		if got := strings.Contains(joined, "\n--add-dir\n"+filepath.Join(work, "cache")+"\n"); got != deepDive {
			t.Errorf("deep dive %v: the package cache is readable: %v", deepDive, got)
		}
	}
}

// What the harness did with its tools is logged on the runner: every call at
// debug, a call outside the checkout and a refused call louder, and the
// refusal is reported to the control plane too.
func TestClaudeStreamLogsWhatTheToolsDid(t *testing.T) {
	checkout := t.TempDir()
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
	var events []string
	emit := func(kind, text string) { events = append(events, kind+": "+text) }
	s := newClaudeStream(emit, log, []string{checkout})

	lines := []string{
		`{"type":"system","subtype":"init"}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"` + filepath.Join(checkout, "main.go") + `"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"1\tpackage main"}]},"tool_result_meta":[{"id":"t1","permission_decision":{"decision":"accept","source":"config","reason_type":"mode"}}]}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"Grep","input":{"pattern":"token","path":"sub/dir"}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t3","name":"Read","input":{"file_path":"/etc/hosts"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"<tool_use_error>File is in a directory that is denied by your permission settings.</tool_use_error>","is_error":true,"tool_use_id":"t3"}]},"tool_result_meta":[{"id":"t3","refused_by":"rule","permission_decision":{"decision":"reject","source":"config","reason_type":"rule"}}]}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t4","name":"Read","input":{"file_path":"` + filepath.Join(checkout, "missing.go") + `"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":[{"type":"text","text":"File does not exist."}],"is_error":true,"tool_use_id":"t4"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t5","name":"Glob","input":{"pattern":"*.pem","path":"../../../etc"}}]}}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"done"}`,
	}
	var final *claudeResult
	for _, l := range lines {
		if res := s.handle([]byte(l)); res != nil {
			final = res
		}
	}
	s.finish()
	if final == nil || final.Result != "done" {
		t.Fatalf("final = %+v", final)
	}
	if s.refused != 1 || s.outside != 2 || len(s.calls) != 5 {
		t.Errorf("refused %d, outside %d, calls %d", s.refused, s.outside, len(s.calls))
	}

	got := strings.Join(events, "\n")
	for _, want := range []string{"tool: Read " + filepath.Join(checkout, "main.go"), "tool: Grep token", "Refused: Read /etc/hosts"} {
		if !strings.Contains(got, want) {
			t.Errorf("events lack %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "missing.go\n") && strings.Contains(got, "Refused: Read "+filepath.Join(checkout, "missing.go")) {
		t.Errorf("a plain error is reported as a refusal:\n%s", got)
	}

	text := logged.String()
	for _, want := range []string{
		`level=DEBUG msg="tool call" tool=Read arg=` + filepath.Join(checkout, "main.go"),
		`level=WARN msg="tool call outside the checkout" tool=Read path=/etc/hosts`,
		`level=INFO msg="tool call refused" tool=Read arg=/etc/hosts reason="File is in a directory that is denied by your permission settings."`,
		`level=DEBUG msg="tool call failed" tool=Read arg=` + filepath.Join(checkout, "missing.go") + ` error="File does not exist."`,
		`level=WARN msg="tool call outside the checkout" tool=Glob path=../../../etc`,
		`level=INFO msg="harness finished" tool_calls=5 refused=1 outside_checkout=2`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("log lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "outside the checkout\" tool=Grep") {
		t.Errorf("a relative path inside the checkout counts as outside it:\n%s", text)
	}

	// Nothing to say stays at debug.
	logged.Reset()
	quiet := newClaudeStream(emit, log, []string{checkout})
	quiet.handle([]byte(lines[1]))
	quiet.finish()
	if !strings.Contains(logged.String(), `level=DEBUG msg="harness finished" tool_calls=1 refused=0 outside_checkout=0`) {
		t.Errorf("a quiet run is not logged at debug:\n%s", logged.String())
	}
}

func TestSandboxEnvironment(t *testing.T) {
	box := &sandbox{cacheDir: "/c"}
	env := box.environ([]string{
		"PATH=/bin", "HOME=/h", "LC_ALL=C", "GITHUB_TOKEN=ghp_x", "NPM_TOKEN=x", "GOFLAGS=-toolexec=evil",
		"ANTHROPIC_API_KEY=sk", "CLAUDE_CODE_USE_BEDROCK=1", "AWS_SECRET_ACCESS_KEY=s",
	})
	got := strings.Join(env, "\n") + "\n"
	for _, want := range []string{"PATH=/bin\n", "LC_ALL=C\n", "ANTHROPIC_API_KEY=sk\n", "AWS_SECRET_ACCESS_KEY=s\n", "GOMODCACHE=/c/go-mod\n", "GOFLAGS=-modcacherw\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("environment lacks %q", strings.TrimSpace(want))
		}
	}
	for _, not := range []string{"GITHUB_TOKEN", "NPM_TOKEN", "toolexec"} {
		if strings.Contains(got, not) {
			t.Errorf("environment has %s", not)
		}
	}
	// What the harness keeps for its model, its commands must not see.
	settings := box.settings(env)
	for _, name := range []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_USE_BEDROCK", "AWS_SECRET_ACCESS_KEY"} {
		if !strings.Contains(settings, `{"name":"`+name+`","mode":"deny"}`) {
			t.Errorf("%s is not hidden from commands: %s", name, settings)
		}
	}
	if strings.Contains(settings, "enableWeakerNestedSandbox") {
		t.Error("the weaker sandbox is on outside a container")
	}
	if !strings.Contains((&sandbox{nested: true}).settings(nil), `"enableWeakerNestedSandbox":true`) {
		t.Error("the nested sandbox is not set in a container")
	}
}

// TestDeepDiveLive runs a real deep dive with the Claude Code CLI on a small
// Go module whose change breaks a test. It uses the model account configured
// on this machine: FAROS_LIVE_HARNESS=1 go test ./pkg/runner -run DeepDiveLive -v
func TestDeepDiveLive(t *testing.T) {
	if os.Getenv("FAROS_LIVE_HARNESS") != "1" {
		t.Skip("set FAROS_LIVE_HARNESS=1 to run against the real Claude Code CLI")
	}
	origin := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", origin}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(origin, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "--quiet", "--initial-branch=main")
	git("config", "uploadpack.allowAnySHA1InWant", "true")
	write("go.mod", "module example.com/calc\n\ngo 1.21\n")
	write("calc.go", "package calc\n\n// Mean returns the average of xs, or 0 for none.\nfunc Mean(xs []int) int {\n\tif len(xs) == 0 {\n\t\treturn 0\n\t}\n\tsum := 0\n\tfor _, x := range xs {\n\t\tsum += x\n\t}\n\treturn sum / len(xs)\n}\n")
	write("calc_test.go", "package calc\n\nimport \"testing\"\n\nfunc TestMean(t *testing.T) {\n\tif Mean([]int{2, 4}) != 3 {\n\t\tt.Fatal(\"mean of 2 and 4\")\n\t}\n\tif Mean(nil) != 0 {\n\t\tt.Fatal(\"mean of nothing\")\n\t}\n}\n")
	// A test that listens on localhost, as tests of servers do.
	write("server_test.go", "package calc\n\nimport (\n\t\"io\"\n\t\"net/http\"\n\t\"net/http/httptest\"\n\t\"testing\"\n)\n\nfunc TestServer(t *testing.T) {\n\tsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, \"ok\") }))\n\tdefer srv.Close()\n\tresp, err := http.Get(srv.URL)\n\tif err != nil {\n\t\tt.Fatal(err)\n\t}\n\tresp.Body.Close()\n}\n")
	git("add", ".")
	git("commit", "--quiet", "-m", "base")
	base := git("rev-parse", "HEAD")
	write("calc.go", "package calc\n\n// Mean returns the average of xs, or 0 for none.\nfunc Mean(xs []int) int {\n\tsum := 0\n\tfor _, x := range xs {\n\t\tsum += x\n\t}\n\treturn sum / len(xs)\n}\n")
	git("commit", "--quiet", "-am", "Simplify Mean")
	head := git("rev-parse", "HEAD")

	svc := &service{workDir: filepath.Join(t.TempDir(), "work"), allowLocalClone: true}
	stream := &fakeStream{ctx: context.Background()}
	prompt := "Review the pull request checked out here: \"git diff " + base + "...HEAD\". " +
		`Answer with a JSON object and nothing else: {"summary": "...", "findings": [{"path": "...", "start_line": 1, "end_line": 1, "severity": "info|warning|error", "body": "...", "suggestion": ""}]}`
	if err := svc.Execute(&farosv1.JobAssignment{RunId: "live", CloneUrl: origin, BaseSha: base, HeadSha: head, Prompt: prompt, DeepDive: true}, stream); err != nil {
		t.Fatal(err)
	}
	ranTests := false
	for _, m := range stream.msgs {
		if e := m.GetEvent(); e != nil {
			t.Logf("[%s] %s", e.GetKind(), e.GetText())
			ranTests = ranTests || (e.GetKind() == "tool" && strings.Contains(e.GetText(), "go test"))
		}
	}
	res := stream.msgs[len(stream.msgs)-1].GetResult()
	if res.GetError() != "" {
		t.Fatalf("review failed: %s", res.GetError())
	}
	t.Logf("summary: %s", res.GetSummary())
	for _, f := range res.GetFindings() {
		t.Logf("finding: %s:%d-%d %s: %s", f.GetPath(), f.GetStartLine(), f.GetEndLine(), f.GetSeverity(), f.GetBody())
	}
	if !ranTests {
		t.Error("the reviewer did not run the tests")
	}
	if !strings.Contains(res.GetSummary(), "Verified") {
		t.Error("the summary has no Verified paragraph")
	}
	if len(res.GetFindings()) == 0 || res.GetFindings()[0].GetPath() != "calc.go" {
		t.Error("the broken function was not reported")
	}
}

// fakeGo puts a `go` on PATH that records each call: its directory, its
// arguments and its environment.
func fakeGo(t *testing.T, script string) (recordDir string) {
	t.Helper()
	bin := t.TempDir()
	recordDir = t.TempDir()
	body := "#!/bin/sh\n" +
		"echo \"$(pwd -P)|$*\" >> '" + recordDir + "/calls'\n" +
		"env > '" + recordDir + "/env'\n" +
		script + "\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return recordDir
}

func TestPrefetchDownloadsGoModulesOutsideTheSandbox(t *testing.T) {
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"go.mod", "go.work", "tools/go.mod", "vendor/dep/go.mod", "pkg/testdata/go.mod", ".hidden/go.mod"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, f), []byte("module example.com/m\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A go.mod that is a link is not followed.
	if err := os.Mkdir(filepath.Join(repo, "linked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(repo, "linked", "go.mod")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTHROPIC_API_KEY", "sk-secret")
	t.Setenv("GOPROXY", "https://proxy.internal.example,direct")
	t.Setenv("GOPRIVATE", "example.com")
	record := fakeGo(t, "")
	box := &sandbox{cacheDir: filepath.Join(t.TempDir(), "cache")}

	var events []string
	prefetch(context.Background(), repo, box, func(kind, text string) { events = append(events, kind+": "+text) })

	want := repo + "|mod download\n" + filepath.Join(repo, "tools") + "|mod download\n" + repo + "|version"
	if got := read(t, filepath.Join(record, "calls")); got != want {
		t.Errorf("go was called as:\n%s\nwant:\n%s", got, want)
	}
	env := "\n" + read(t, filepath.Join(record, "env")) + "\n"
	for _, kv := range []string{
		"GOMODCACHE=" + filepath.Join(box.cacheDir, "go-mod"), "GOPROXY=https://proxy.golang.org", "GOVCS=*:off",
		"GOENV=off", "GOPRIVATE=", "GOSUMDB=sum.golang.org",
	} {
		if !strings.Contains(env, "\n"+kv+"\n") {
			t.Errorf("the download's environment lacks %s", kv)
		}
	}
	if strings.Contains(env, "sk-secret") || strings.Contains(env, "proxy.internal.example") {
		t.Errorf("the download's environment carries this machine's own settings:\n%s", env)
	}
	if len(events) != 2 || !strings.Contains(events[0], "2 module(s)") || !strings.Contains(events[1], "downloaded") {
		t.Errorf("events: %q", events)
	}
}

func TestPrefetchFailureDoesNotStopTheReview(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/m\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeGo(t, "echo 'go: example.com/x@v1.0.0: module lookup disabled' >&2; exit 1")
	var events []string
	prefetch(context.Background(), repo, &sandbox{cacheDir: t.TempDir()}, func(kind, text string) { events = append(events, kind+": "+text) })
	if len(events) != 2 || !strings.HasPrefix(events[1], "log: Could not download the Go dependencies of go.mod") ||
		!strings.Contains(events[1], "module lookup disabled") {
		t.Errorf("events: %q", events)
	}
}

func TestPrefetchWithoutGoModulesDoesNothing(t *testing.T) {
	record := fakeGo(t, "")
	prefetch(context.Background(), t.TempDir(), &sandbox{cacheDir: t.TempDir()}, func(kind, text string) {
		t.Errorf("unexpected event %s: %s", kind, text)
	})
	if _, err := os.Stat(filepath.Join(record, "calls")); err == nil {
		t.Error("go was run though the checkout has no go.mod")
	}
}
