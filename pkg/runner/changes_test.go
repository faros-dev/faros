package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
)

// checkoutWith makes a repository with one commit of the given files.
func checkoutWith(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	// The harness is given the real path; so are the tests.
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "--quiet"}, {"add", "."}, {"commit", "--quiet", "-m", "one"}} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func TestChangesAreReadWithoutTrustingTheCheckout(t *testing.T) {
	repo := checkoutWith(t, map[string]string{
		".gitignore":   "build/\n",
		"keep.txt":     "same\n",
		"edit.txt":     "old\n",
		"gone.txt":     "bye\n",
		"run.sh":       "#!/bin/sh\n",
		"dir/inner.go": "package dir\n",
		"dir/other.go": "package dir\n",
	})
	ctx := context.Background()
	before, err := takeSnapshot(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}

	// What an untrusted harness, and whatever it ran, may have left behind.
	outside := t.TempDir()
	marker := filepath.Join(outside, "ran")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(outside, "inner.go"), "the machine's own secret\n")
	write(filepath.Join(outside, "fresh.txt"), "another secret\n")
	write(filepath.Join(repo, "edit.txt"), "new\n")
	write(filepath.Join(repo, "added/new.txt"), "hello\n")
	write(filepath.Join(repo, "build/out.bin"), "ignored\n")
	if err := os.Remove(filepath.Join(repo, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(repo, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A tracked directory swapped for a link out of the checkout: its files
	// must read as gone, not as whatever the link leads to.
	if err := os.RemoveAll(filepath.Join(repo, "dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("keep.txt", filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	// A repository's configuration can name a command for git to run.
	write(filepath.Join(repo, ".git", "config"), "[core]\n\tfsmonitor = touch "+marker+"\n\tworktree = "+outside+"\n")

	changes, err := before.changes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*farosv1.FileChange{}
	for _, c := range changes {
		got[c.Path] = c
	}
	want := map[string]string{
		"edit.txt":      "100644 new\n",
		"added/new.txt": "100644 hello\n",
		"run.sh":        "100755 #!/bin/sh\n",
		"link":          "120000 keep.txt",
		// The directory itself is now a link, which is what git would record.
		"dir":          "120000 " + outside,
		"gone.txt":     "deleted",
		"dir/inner.go": "deleted",
		"dir/other.go": "deleted",
	}
	for path, w := range want {
		c := got[path]
		switch {
		case c == nil:
			t.Errorf("%s is not among the changes", path)
		case w == "deleted" && !c.Deleted:
			t.Errorf("%s = %+v, want it deleted", path, c)
		case w != "deleted" && (c.Deleted || c.Mode+" "+string(c.Content) != w):
			t.Errorf("%s = %s %q, want %q", path, c.Mode, c.Content, w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("changes = %v", got)
	}
	for _, c := range changes {
		if strings.Contains(string(c.Content), "secret") {
			t.Errorf("%s carries a file from outside the checkout: %q", c.Path, c.Content)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("git ran a command the checkout's configuration named")
	}
}

func TestChangeLimits(t *testing.T) {
	repo := checkoutWith(t, map[string]string{"a.txt": "a\n"})
	ctx := context.Background()
	before, err := takeSnapshot(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "big.bin"), make([]byte, maxChangeBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := before.changes(ctx); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("a change larger than the limit: %v", err)
	}
	// With .git replaced there is no telling what git would be asked.
	if err := os.Remove(filepath.Join(repo, "big.bin")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(repo, ".git"), filepath.Join(repo, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git"), []byte("gitdir: /elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := before.changes(ctx); err == nil || !strings.Contains(err.Error(), ".git directory was replaced") {
		t.Errorf("a replaced .git: %v", err)
	}
}

func TestExecuteReturnsTheChange(t *testing.T) {
	origin, base, head := gitRepo(t)
	const answer = `'{"type":"result","subtype":"success","is_error":false,"result":"","structured_output":{"reply":"Fixed it.","commit_message":"Make broken() do something","pull_request_title":"Fix broken()","pull_request_body":"It did nothing."}}'`
	record := fakeClaude(t, "printf 'package main\\n\\nfunc fixed() {}\\n' > main.go\necho test > main_test.go\necho "+answer)
	svc := &service{workDir: filepath.Join(t.TempDir(), "work"), allowLocalClone: true}
	job := &farosv1.JobAssignment{
		RunId: "run-1", CloneUrl: origin, BaseSha: base, HeadSha: head, Prompt: "Answer the thread.",
		Kind: farosv1.JobKind_JOB_KIND_FOLLOW_UP, MayChange: true,
	}
	stream := &fakeStream{ctx: context.Background()}
	if err := svc.Execute(job, stream); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	res := stream.msgs[len(stream.msgs)-1].GetResult()
	if res.GetError() != "" {
		t.Fatalf("result error: %s", res.GetError())
	}
	change := res.GetChange()
	if res.GetReply() != "Fixed it." || change.GetCommitMessage() != "Make broken() do something" ||
		change.GetPullRequestTitle() != "Fix broken()" || change.GetPullRequestBody() != "It did nothing." {
		t.Errorf("result = %v", res)
	}
	files := map[string]string{}
	for _, f := range change.GetFiles() {
		files[f.Path] = f.Mode + " " + string(f.Content)
	}
	if len(files) != 2 || files["main.go"] != "100644 package main\n\nfunc fixed() {}\n" || files["main_test.go"] != "100644 test\n" {
		t.Errorf("files = %v", files)
	}

	// The harness may edit the checkout, there and nowhere else, and not
	// the repository's own .git directory.
	args := strings.Split(read(t, filepath.Join(record, "args")), "\n")
	// Rules are matched against the real path, which on macOS is not the
	// one a temporary directory is known by.
	realWork, err := filepath.EvalSymlinks(svc.workDir)
	if err != nil {
		t.Fatal(err)
	}
	cwd := realWork + strings.TrimPrefix(read(t, filepath.Join(record, "cwd")), svc.workDir)
	joined := strings.Join(args, "\n")
	for _, want := range []string{"Read,Grep,Glob,Bash,Edit,Write", "Edit(/" + cwd + "/**)", "--disallowedTools\nEdit(/" + cwd + "/.git/**)", `"commit_message"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("claude was not called with %q:\n%s", want, joined)
		}
	}
	for _, a := range args {
		if a == "Edit" || a == "Write" || a == "Bash" || strings.Contains(a, "bypassPermissions") {
			t.Errorf("the harness was allowed %q without bounds", a)
		}
	}
	if stdin := read(t, filepath.Join(record, "stdin")); !strings.Contains(stdin, "edit files in the checkout") || strings.Contains(stdin, "read-only by design") {
		t.Errorf("the prompt does not say what may be done:\n%s", stdin)
	}

	// Edits without a commit message are scratch work, not a change.
	fakeClaude(t, `echo scratch > notes.txt
echo '{"type":"result","subtype":"success","is_error":false,"result":"","structured_output":{"reply":"It is fine as it is.","commit_message":""}}'`)
	stream = &fakeStream{ctx: context.Background()}
	if err := svc.Execute(job, stream); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res := stream.msgs[len(stream.msgs)-1].GetResult(); res.GetChange() != nil || res.GetReply() != "It is fine as it is." {
		t.Errorf("an answer without a change: %v", res)
	}

	// A job that may not change the code gets no change back, whatever the
	// harness did and said.
	job.MayChange = false
	fakeClaude(t, "echo x > main.go\necho "+answer)
	stream = &fakeStream{ctx: context.Background()}
	if err := svc.Execute(job, stream); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res := stream.msgs[len(stream.msgs)-1].GetResult(); res.GetChange() != nil || res.GetError() != "" {
		t.Errorf("a job that may not change the code: %v", res)
	}

	// A change that holds the model credential is not sent.
	job.MayChange = true
	job.Model = &farosv1.ModelAccess{Kind: "anthropic", Secret: "key-SECRET-123", AuthScheme: "api_key"}
	fakeClaude(t, "echo key-SECRET-123 > leak.txt\necho "+answer)
	stream = &fakeStream{ctx: context.Background()}
	if err := svc.Execute(job, stream); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res := stream.msgs[len(stream.msgs)-1].GetResult(); res.GetChange() != nil || !strings.Contains(res.GetError(), "model credential") {
		t.Errorf("a change holding the credential: %v", res)
	}
}

// TestSquashIn brings a pull request's commit onto a base that moved on: a
// file both changed conflicts, a file only the pull request added is there
// as a new file, and HEAD stays the base, so the change read afterwards is
// the whole pull request.
func TestSquashIn(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "--quiet", "--initial-branch=main")
	write("go.mod", "module x\n\nrequire golang.org/x/crypto v0.58.0\n")
	write("README", "x\n")
	git("add", ".")
	git("commit", "--quiet", "-m", "base")
	git("checkout", "--quiet", "-b", "pr")
	write("go.mod", "module x\n\nrequire golang.org/x/crypto v0.59.0\n")
	write("new.go", "package x\n")
	git("add", ".")
	git("commit", "--quiet", "-m", "bump")
	pr := git("rev-parse", "HEAD")
	git("checkout", "--quiet", "main")
	write("go.mod", "module x\n\nrequire golang.org/x/crypto v0.58.1\n")
	git("commit", "--quiet", "-am", "moved on")
	main := git("rev-parse", "HEAD")

	before, err := takeSnapshot(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	conflicts, err := squashIn(ctx, repo, pr)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(conflicts, []string{"go.mod"}) {
		t.Errorf("conflicts = %v", conflicts)
	}
	if got := git("rev-parse", "HEAD"); got != main {
		t.Errorf("HEAD moved to %s", got)
	}
	if mod, _ := os.ReadFile(filepath.Join(repo, "go.mod")); !strings.Contains(string(mod), "<<<<<<<") {
		t.Errorf("go.mod has no conflict markers:\n%s", mod)
	}
	// The harness resolves the conflict.
	write("go.mod", "module x\n\nrequire golang.org/x/crypto v0.59.0\n")
	changed, err := before.changes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, c := range changed {
		paths = append(paths, c.GetPath())
	}
	slices.Sort(paths)
	if !slices.Equal(paths, []string{"go.mod", "new.go"}) {
		t.Errorf("changed = %v", paths)
	}
	if note := squashNote(pr, conflicts); !strings.Contains(note, "- go.mod") || !strings.Contains(note, pr) {
		t.Errorf("note = %q", note)
	}

	// A commit that applies cleanly leaves nothing to resolve.
	git("checkout", "--quiet", "--", ".")
	git("clean", "--quiet", "-fd")
	git("checkout", "--quiet", "-b", "clean", main)
	write("other.txt", "y\n")
	git("add", ".")
	git("commit", "--quiet", "-m", "other")
	other := git("rev-parse", "HEAD")
	git("checkout", "--quiet", "main")
	if conflicts, err := squashIn(ctx, repo, other); err != nil || len(conflicts) != 0 {
		t.Errorf("a clean squash: %v, %v", conflicts, err)
	}
}
