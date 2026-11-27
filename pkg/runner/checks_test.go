package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
)

// changedRepo commits files as a base, then changed as a head, and returns
// the repository and both SHAs.
func changedRepo(t *testing.T, files, changed map[string]string) (dir, base, head string) {
	t.Helper()
	dir = t.TempDir()
	// The checkout's path is taken out of tool output, and macOS reports
	// temporary directories by their real path.
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	git := func(args ...string) string {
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
	write := func(set map[string]string) {
		for name, body := range set {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		git("add", ".")
	}
	git("init", "--quiet", "--initial-branch=main")
	write(files)
	git("commit", "--quiet", "-m", "base")
	base = git("rev-parse", "HEAD")
	write(changed)
	git("commit", "--quiet", "-m", "head")
	return dir, base, git("rev-parse", "HEAD")
}

func needs(t *testing.T, tool string) {
	t.Helper()
	if _, err := exec.LookPath(tool); err != nil {
		t.Skipf("no %s on PATH", tool)
	}
}

func checksNote(t *testing.T, dir, base, head string, checks ...string) string {
	t.Helper()
	return runChecks(context.Background(), dir, &reagentv1.JobAssignment{BaseSha: base, HeadSha: head}, checks, func(string, string) {})
}

func TestGoCheckReportsWhatDoesNotCompile(t *testing.T) {
	needs(t, "go")
	dir, base, head := changedRepo(t, map[string]string{
		"go.mod":         "module example.com/root\n\ngo 1.21\n",
		"main.go":        "package main\n\nfunc main() {}\n",
		"tools/go.mod":   "module example.com/tools\n\ngo 1.21\n",
		"tools/tool.go":  "package tools\n\nfunc Tool() int { return 1 }\n",
		"other/go.mod":   "module example.com/other\n\ngo 1.21\n",
		"other/other.go": "package other\n",
		"script.py":      "x = 1\n",
	}, map[string]string{
		"main.go":       "package main\n\nfunc main() { undefinedThing() }\n",
		"tools/tool.go": "package tools\n\nfunc Tool() int { return 2 }\n",
		"script.py":     "x = (\n",
	})
	note := checksNote(t, dir, base, head, CheckGo)
	for _, want := range []string{
		"### Go module in the repository root",
		"`go build -o /dev/null ./...`: failed.",
		"undefined: undefinedThing",
		"### Go module in tools",
		"`go vet ./...`: passed.",
	} {
		if !strings.Contains(note, want) {
			t.Errorf("note lacks %q:\n%s", want, note)
		}
	}
	// The module nothing changed in is left alone, a check that is off does
	// not run, and paths are relative.
	if strings.Contains(note, "other") || strings.Contains(note, "Python") || strings.Contains(note, dir) {
		t.Errorf("note mentions an untouched module, another language or the checkout's path:\n%s", note)
	}
	if entries, _ := filepath.Glob(filepath.Join(dir, "root*")); len(entries) != 0 {
		t.Errorf("the build left files in the checkout: %v", entries)
	}
}

func TestSyntaxChecksReportWhatDoesNotParse(t *testing.T) {
	for _, tc := range []struct {
		check, tool, good, bad, goodBody, badBody, want string
	}{
		{"python", "python3", "ok.py", "bad.py", "x = 1\n", "def f(:\n", "bad.py:1"},
		{"javascript", "node", "ok.mjs", "bad.js", "export const x = 1;\n", "function (\n", "bad.js"},
		// Good.java uses a class that does not exist: only syntax counts.
		{"java", "javac", "a/Good.java", "a/Bad.java", "package a;\nimport missing.Thing;\nclass Good { Thing t; }\n", "package a;\nclass Bad { void f() { int x = ; } }\n", "Bad.java:2"},
		{"ruby", "ruby", "ok.rb", "bad.rb", "x = 1\n", "def f(\n", "bad.rb"},
		{"php", "php", "ok.php", "bad.php", "<?php $x = 1;\n", "<?php function (\n", "bad.php"},
		{"shell", "bash", "ok.sh", "bad.sh", "echo hi\n", "if true; then\n", "bad.sh"},
	} {
		t.Run(tc.check, func(t *testing.T) {
			needs(t, tc.tool)
			dir, base, head := changedRepo(t,
				map[string]string{"readme.md": "a\n", "gone" + filepath.Ext(tc.bad): tc.badBody},
				map[string]string{tc.good: tc.goodBody})
			// A deleted file is not checked.
			if err := os.Remove(filepath.Join(dir, "gone"+filepath.Ext(tc.bad))); err != nil {
				t.Fatal(err)
			}
			if note := checksNote(t, dir, base, head, tc.check); !strings.Contains(note, "1 changed file(s): passed.") {
				t.Errorf("a file that parses was not reported as passing:\n%s", note)
			}

			dir, base, head = changedRepo(t, map[string]string{"readme.md": "a\n"},
				map[string]string{tc.good: tc.goodBody, tc.bad: tc.badBody})
			note := checksNote(t, dir, base, head, tc.check)
			if !strings.Contains(note, "2 changed file(s): failed.") || !strings.Contains(note, tc.want) {
				t.Errorf("the file that does not parse was not reported (want %q):\n%s", tc.want, note)
			}
			if strings.Contains(note, filepath.Base(tc.good)+":") || strings.Contains(note, dir) {
				t.Errorf("note blames the good file or shows the checkout's path:\n%s", note)
			}
			if out, _ := exec.Command("git", "-C", dir, "status", "--porcelain").Output(); len(out) != 0 {
				t.Errorf("the check left files in the checkout:\n%s", out)
			}
		})
	}
}

func TestChecksSayWhenNothingApplies(t *testing.T) {
	dir, base, head := changedRepo(t, map[string]string{"readme.md": "a\n"}, map[string]string{"readme.md": "b\n"})
	note := checksNote(t, dir, base, head, CheckGo, "python")
	if !strings.Contains(note, "nothing was checked") || !strings.Contains(note, "not a fault") {
		t.Errorf("unexpected note:\n%s", note)
	}
}

func TestSyntaxCheckSkipsSymlinks(t *testing.T) {
	needs(t, "bash")
	dir, _, _ := changedRepo(t, map[string]string{"readme.md": "a\n"}, map[string]string{"real.sh": "echo hi\n"})
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link.sh")); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	syntaxChecks[len(syntaxChecks)-1].run(context.Background(), &b, dir, []string{"real.sh", "link.sh", "gone.sh"}, func(string, string) {})
	if !strings.Contains(b.String(), "1 changed file(s): passed.") {
		t.Errorf("unexpected report:\n%s", b.String())
	}
}

func TestParseChecks(t *testing.T) {
	got, err := ParseChecks(" python, go ,python")
	if err != nil || strings.Join(got, ",") != "go,python" {
		t.Errorf("got %v, %v", got, err)
	}
	if all, _ := ParseChecks("all"); len(all) != len(CheckNames()) {
		t.Errorf("all = %v", all)
	}
	if none, err := ParseChecks(""); err != nil || len(none) != 0 {
		t.Errorf("empty = %v, %v", none, err)
	}
	if _, err := ParseChecks("go,cobol"); err == nil {
		t.Error("an unknown check was accepted")
	}
}

func TestCheckEnvDropsFlagsAndModelSecrets(t *testing.T) {
	env := checkEnv([]string{"PATH=/bin", "GOFLAGS=-toolexec=evil", "NODE_OPTIONS=--require=x", "ANTHROPIC_API_KEY=secret", "HOME=/h"})
	if got := strings.Join(env, " "); got != "PATH=/bin HOME=/h" {
		t.Errorf("env = %q", got)
	}
}

func TestInstalledServiceIsReadBack(t *testing.T) {
	for name, argv := range map[string][]string{
		"launchd": plistArgs(launchdPlist(awkwardSpec)),
		"systemd": unitArgs(systemdUnitFile(awkwardSpec)),
		// The form written before the arguments were quoted.
		"systemd, older": unitArgs("[Service]\nExecStart=" + systemdQuote(awkwardSpec.Executable) + " runner start --state-dir " + systemdQuote(awkwardSpec.StateDir) + "\n"),
	} {
		want := []string{awkwardSpec.Executable, "runner", "start", "--state-dir", awkwardSpec.StateDir}
		if strings.Join(argv, "\x00") != strings.Join(want, "\x00") {
			t.Errorf("%s: read %q, want %q", name, argv, want)
		}
	}
}
