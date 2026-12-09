package runner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	farosv1 "github.com/faros-dev/faros/api/gen/faros/v1"
)

// A review normally only reads: the pull request is untrusted, and the
// harness runs as the user who owns the runner. With deep dive switched on for
// a runner, the harness may also run commands in the checkout: build the
// project, run its tests, write a throwaway test to confirm a suspicion.
//
// That runs the pull request's code on this machine, so every command the
// harness starts is confined by its sandbox (Seatbelt on macOS, bubblewrap on
// Linux):
//
//   - It can write only inside the checkout, the runner's own package caches
//     and the temporary directory. The user's module and package caches are
//     not used, so nothing a pull request does can end up in the user's own
//     builds.
//   - It cannot read the places credentials usually live in, nor the runner's
//     registration.
//   - It reaches the network only through an allowlist of package registries.
//   - It sees no model credentials: they are removed from its environment.
//
// The harness refuses to start when it cannot set the sandbox up. Reading is
// limited by a list of known places, not to the checkout alone: toolchains
// live all over a home directory, and a build that cannot read them is no use.

// readOnlyNote is appended to the prompt when deep dive is off, for a review
// and for a follow-up alike.
const readOnlyNote = "\n\n## What you can run\n\n" +
	"This review is read-only by design: you can read files and run read-only git commands, and nothing else. " +
	"Nothing was compiled or tested, and you cannot do either. That is how reviews are set up here, not a fault " +
	"of the environment, so do not report it as one.\n"

// editOnlyNote takes readOnlyNote's place when the harness may change the
// code but deep dive is off.
const editOnlyNote = "\n\n## What you can run\n\n" +
	"You can read files, run read-only git commands, and edit files in the checkout with your file tools. Nothing else: " +
	"you cannot compile, run tests or run any other command, so a change you make is unverified until the pull request's " +
	"checks have run on it. Say so where it matters. That is how this is set up, not a fault of the environment.\n"

// sandboxLimits says what a command can and cannot do during a deep dive.
const sandboxLimits = "Commands run in a sandbox. They can write inside the checkout and under $TMPDIR, listen on localhost, " +
	"reach package registries to download dependencies, and nothing else: no other network, no credentials, no Docker, " +
	"no databases or other services."

// followUpDeepDiveNote is deepDiveNote for a follow-up: the question is
// narrower than a review, so the note asks for the one check that settles it
// instead of the whole list.
func followUpDeepDiveNote(job *farosv1.JobAssignment, timeout time.Duration) string {
	return fmt.Sprintf(`

## Deep dive

Besides reading the code you can run commands in the checkout, and should wherever running settles the question better than reading does. What you ran and saw counts for more than what you reasoned out.

- Someone says your comment is wrong, or that the problem is fixed: make it happen or show that it cannot. Run the test that covers the code, or write a small temporary test or script that exercises exactly the case in question, and run it.
- The question is whether behaviour changed: run the same thing at the base commit too. A copy of it is made with "mkdir -p $TMPDIR/base && git archive %s | tar -x -C $TMPDIR/base".
- You propose code: compile it, and run the test it has to pass, before you offer it.

Put what you ran and the lines of output that show the result in the reply, kept short. Say plainly when something was reasoned out and not run.

Rules for running things:

- %s When something cannot run for that reason, say in one sentence what was left unverified.
- Temporary tests, scripts and copies are yours, not the pull request's. Changes you make to the checkout are thrown away afterwards.
- Keep it in proportion: a question is answered with the narrowest run that settles it, not with the whole test suite. Put a time limit on anything that might hang. The whole answer has about %d minutes.
- Do not install system packages or change the toolchains on this machine.
`, job.GetBaseSha(), sandboxLimits, int(timeout.Minutes()))
}

// deepDiveNote is the part of the prompt that tells the harness what a deep
// dive is. It does not depend on the language: the harness works out how the
// project builds from what is in the checkout.
func deepDiveNote(job *farosv1.JobAssignment, timeout time.Duration) string {
	return fmt.Sprintf(`

## Deep dive

This is a deep-dive review: besides reading the code you can run commands in the checkout, and you are expected to. Verify what you would otherwise only suspect. The base commit is %s.

You have more than a model reading a diff has: a shell, the toolchains on this machine, the whole repository and its history. Use them. What you ran and saw counts for more than what you reasoned out, so run things.

Do these, in this order, as far as they apply to the change:

1. **Build.** Work out how the project builds from what is in the repository (Makefile, go.mod, package.json, pyproject.toml, pom.xml, build.gradle, Cargo.toml, CI workflows and the like) and compile the parts the pull request touches. Run the type checker, vet or linter the repository itself is set up to use, if it is quick.
2. **Test.** Run the existing tests that cover the changed code: the packages or files the pull request touches first, more only if that is cheap. Use what the toolchain offers for the kind of change: a race detector for concurrent code, a sanitizer, a short fuzz run for parsers and input handling. When a test fails, find out whether the pull request broke it by running the same test at the base commit.
3. **Compare with the base.** Make a copy of the base commit, for example with "mkdir -p $TMPDIR/base && git archive %s | tar -x -C $TMPDIR/base", and run the same thing on both sides wherever the question is "did this change behaviour": the same test, the same input, the same command. Report differences the pull request does not announce.
4. **Run it.** Where the change is to something that can be started (a command-line tool, a server, a script, a library function), start it or call it with real inputs, including the awkward ones: empty, huge, malformed, concurrent, repeated. Servers may listen on localhost. Check that what the pull request says it does is what happens.
5. **Prove your suspicions.** When you think something is wrong (an unhandled case, an off-by-one, a race, a wrong error path), write a small temporary test or script that shows it, and run it. Report a problem as confirmed only if you saw it happen; if you could not make it happen, either drop it or say plainly that it is unverified.
6. **Generated and derived files.** If the repository generates code, lockfiles or documentation, run the generator the repository uses and see with "git status" and "git diff" whether the pull request left them stale. The same for dependency files: check they are tidy and that nothing new is unused.
7. **Performance.** Where the pull request claims to be faster, or touches a hot path, run the repository's benchmarks for it on both commits, or time it yourself, and report numbers.
8. **Missing tests.** Say where changed behaviour has no test, naming the case that should be covered. If you wrote a temporary test that found a bug, put it in the finding so it can be added.
9. **Duplicates.** Search the repository for functions, helpers, types, configuration and features that already do what the pull request adds. Where it reimplements something that exists, name the existing one with its path and say whether it could have been used.

How much to trust what you find:

- A problem you reproduced is a fact. Report it with severity "error" or "warning" as it deserves, and put the evidence in the finding: the command you ran and the lines of output that show it, kept short.
- A problem you only reasoned out is a claim. Report it only if you are confident, and say that it was not run.
- Passing checks are worth saying too, once, in the summary: they tell the author what no longer needs checking by hand.

Rules for running things:

- %s When something cannot run for that reason, say in one sentence what was left unverified. That is how these reviews are set up, not a fault of the pull request or of the environment.
- Temporary tests, scripts and copies are yours, not the pull request's. Never report a finding on a file you created, and report findings only on lines of the pull request as it was checked out. Changes you make to the checkout are thrown away after the review.
- Put a time limit on anything that might hang, and do not start test suites that take longer than a few minutes when a narrower run answers the question. The whole review has about %d minutes.
- Do not install system packages or change the toolchains on this machine.

Begin the summary with a short "Verified" paragraph: what you built, which tests you ran and how they ended, what you reproduced, and what you could not run.
`, job.GetBaseSha(), job.GetBaseSha(), sandboxLimits, int(timeout.Minutes()))
}

// sandbox is how the harness is confined during a deep dive.
type sandbox struct {
	// cacheDir holds the package caches of the tools the harness runs. It
	// outlives the run, so a second review does not download everything
	// again, and belongs to the runner alone.
	cacheDir string
	// denyRead are the paths commands may not read.
	denyRead []string
	// nested is set inside a container, where the sandbox cannot mount its
	// own /proc and the container is the outer wall.
	nested bool
}

// secretPlaces are where credentials usually are, relative to the home
// directory.
var secretPlaces = []string{
	".ssh", ".aws", ".azure", ".gnupg", ".kube", ".docker", ".netrc", ".npmrc", ".pypirc", ".git-credentials",
	".config/gcloud", ".config/gh", ".config/op", ".config/hub", ".config/git", ".config/doctl", ".config/helm",
	".claude", ".claude.json", ".codex", ".opencode", ".terraform.d", ".vault-token", ".password-store",
	".bash_history", ".zsh_history", ".local/share/keyrings", ".mozilla", ".config/google-chrome", ".config/chromium",
	".m2/settings.xml", ".gradle/gradle.properties", ".cargo/credentials", ".cargo/credentials.toml",
	"Library/Keychains", "Library/Cookies", "Library/Mail", "Library/Messages", "Library/Application Support",
	"Documents", "Desktop", "Downloads",
}

// registries are the hosts a build may download dependencies from. Code
// hosts are not among them: a host that takes uploads from anyone is a way
// out for whatever the pull request's code can read.
var registries = []string{
	"proxy.golang.org", "sum.golang.org",
	"registry.npmjs.org", "registry.yarnpkg.com",
	"pypi.org", "files.pythonhosted.org",
	"repo.maven.apache.org", "repo1.maven.org", "plugins.gradle.org", "services.gradle.org", "downloads.gradle.org",
	"crates.io", "static.crates.io", "index.crates.io",
	"rubygems.org", "index.rubygems.org",
	"repo.packagist.org",
	"api.nuget.org",
}

// sandboxTools are the programs the harness's sandbox is made of, by
// operating system. macOS has its own built in.
var sandboxTools = map[string][]string{"linux": {"bwrap", "socat"}}

// sandboxPackages is what the programs are called where they are installed
// from.
var sandboxPackages = map[string]string{"bwrap": "bubblewrap", "socat": "socat"}

// missingSandboxTools says, in one sentence for the person who looks after
// the runner, which of the sandbox's programs this machine lacks. It is empty
// when there are none. The harness would refuse to start too, but at more
// length and after the checkout.
func missingSandboxTools(goos string, lookPath func(string) (string, error)) string {
	var missing, packages []string
	for _, tool := range sandboxTools[goos] {
		if _, err := lookPath(tool); err != nil {
			missing = append(missing, tool)
			packages = append(packages, sandboxPackages[tool])
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("Deep dive needs %s on this runner. Install it (sudo apt install %s) or switch deep dive off for the runner.",
		strings.Join(missing, " and "), strings.Join(packages, " "))
}

// deniedReads are the paths no run may read, with the harness's own file
// tools and with the commands of a deep dive alike: where this machine's
// credentials usually are, and the runner's own state beside the work
// directory. The harness runs with the runner user's Claude Code settings,
// which may well allow reading the whole home directory; a deny rule wins
// over those.
func (s *service) deniedReads() []string {
	var paths []string
	if home, err := os.UserHomeDir(); err == nil {
		for _, p := range secretPlaces {
			paths = append(paths, filepath.Join(home, filepath.FromSlash(p)))
		}
	}
	if !s.pod {
		// The work directory sits in the runner's state directory, next to
		// the credential the runner holds. Everything there but the work
		// directory is off limits.
		state := filepath.Dir(s.workDir)
		if entries, err := os.ReadDir(state); err == nil {
			for _, e := range entries {
				if p := filepath.Join(state, e.Name()); p != s.workDir {
					paths = append(paths, p)
				}
			}
		}
	}
	return paths
}

// newSandbox prepares the sandbox for runs of this service.
func (s *service) newSandbox() (*sandbox, error) {
	box := &sandbox{cacheDir: filepath.Join(s.workDir, "cache"), nested: s.pod, denyRead: s.deniedReads()}
	if err := os.MkdirAll(box.cacheDir, 0o700); err != nil {
		return nil, fmt.Errorf("create the cache directory: %w", err)
	}
	return box, nil
}

// harnessEnvPrefixes are the variables the harness needs to reach its model.
// The harness gets them; the commands it runs do not.
var harnessEnvPrefixes = []string{"ANTHROPIC_", "CLAUDE_", "AWS_", "GOOGLE_", "CLOUD_ML_", "VERTEX_"}

// passEnv are the other variables a deep dive keeps. Everything else this
// machine has in its environment, tokens of other tools among it, is dropped.
var passEnv = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true, "LANG": true, "TERM": true, "TZ": true,
	"TMPDIR": true, "SSL_CERT_FILE": true, "SSL_CERT_DIR": true, "NODE_EXTRA_CA_CERTS": true,
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true, "http_proxy": true, "https_proxy": true, "no_proxy": true,
	"GOROOT": true, "GOPATH": true, "GOTOOLCHAIN": true, "JAVA_HOME": true, "NVM_DIR": true, "PYENV_ROOT": true,
	"RUSTUP_HOME": true, "GVM_ROOT": true,
}

func harnessVar(name string) bool {
	for _, p := range harnessEnvPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// environ is the harness's environment for a deep dive: what it needs from
// base, plus package caches pointed at the runner's own directory.
func (b *sandbox) environ(base []string) []string {
	var env []string
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if passEnv[name] || strings.HasPrefix(name, "LC_") || harnessVar(name) {
			env = append(env, kv)
		}
	}
	cache := func(name string) string { return filepath.Join(b.cacheDir, name) }
	return append(env,
		"GOCACHE="+cache("go-build"),
		"GOMODCACHE="+cache("go-mod"),
		// Without it the module cache is read-only even to its owner.
		"GOFLAGS=-modcacherw",
		"XDG_CACHE_HOME="+cache("xdg"),
		"npm_config_cache="+cache("npm"),
		"YARN_CACHE_FOLDER="+cache("yarn"),
		"PIP_CACHE_DIR="+cache("pip"),
		"CARGO_HOME="+cache("cargo"),
		"GRADLE_USER_HOME="+cache("gradle"),
		"MAVEN_OPTS=-Dmaven.repo.local="+cache("maven"),
	)
}

// settings is the harness configuration that switches the sandbox on. env is
// the harness's final environment: every model variable in it is named, so
// the sandbox takes it away from the commands.
func (b *sandbox) settings(env []string) string {
	type envVar struct {
		Name string `json:"name"`
		Mode string `json:"mode"`
	}
	hidden := []envVar{}
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); harnessVar(name) {
			hidden = append(hidden, envVar{Name: name, Mode: "deny"})
		}
	}
	sort.Slice(hidden, func(i, j int) bool { return hidden[i].Name < hidden[j].Name })
	box := map[string]any{
		"enabled": true,
		// Sandboxed commands need no approval; there is nobody to give it.
		"autoAllowBashIfSandboxed": true,
		// No running outside the sandbox when a command fails inside it.
		"allowUnsandboxedCommands": false,
		// No sandbox, no review: never fall back to running unconfined.
		"failIfUnavailable": true,
		"filesystem": map[string]any{
			"allowWrite": []string{b.cacheDir},
			"denyRead":   b.denyRead,
		},
		"network": map[string]any{
			"allowedDomains":  registries,
			"strictAllowlist": true,
			// Tests start servers on localhost all the time.
			"allowLocalBinding": true,
		},
		"credentials": map[string]any{"envVars": hidden},
	}
	if b.nested {
		box["enableWeakerNestedSandbox"] = true
	}
	out, _ := json.Marshal(map[string]any{"sandbox": box})
	return string(out)
}
