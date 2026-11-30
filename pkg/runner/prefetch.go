package runner

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// A deep dive reaches the network only through an allowlist of package
// registries, and Go's is not enough on its own: proxy.golang.org hands large
// modules, and every Go toolchain, on to storage.googleapis.com. That host
// takes uploads from anyone with an account, so it stays off the allowlist,
// and a build that needs a newer toolchain or a big dependency would stop
// right there.
//
// So before the sandbox starts, the runner downloads what the checkout's Go
// modules name into the cache the sandbox builds from. "go mod download" only
// fetches: it compiles nothing and runs nothing from the pull request. What
// it fetches is still chosen by the pull request, so it is held to the public
// module proxy and checksum database, with no version control and none of
// this machine's own Go settings.

// prefetchTimeout bounds the download for one run. What is not there by then
// is left to the sandbox, which gets whatever its allowlist lets through.
const prefetchTimeout = 5 * time.Minute

// maxGoModules bounds how many modules of one checkout are downloaded for.
const maxGoModules = 20

// goModuleDirs are the directories of the checkout that hold a go.mod, the
// root first. Vendored and hidden trees and test data are left out: their
// modules are not what gets built.
func goModuleDirs(repo string) []string {
	var dirs []string
	_ = filepath.WalkDir(repo, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if path != repo && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") ||
				name == "vendor" || name == "node_modules" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		// A regular file only: a go.mod that is a link could point anywhere.
		if d.Name() == "go.mod" && d.Type().IsRegular() {
			dirs = append(dirs, filepath.Dir(path))
			if len(dirs) >= maxGoModules {
				return filepath.SkipAll
			}
		}
		return nil
	})
	return dirs
}

// prefetchEnv is the environment of a download: the sandbox's own, so the
// files land in the cache its commands use, without the model credentials and
// with Go held to the public proxy.
func prefetchEnv(box *sandbox) []string {
	var env []string
	for _, kv := range box.environ(os.Environ()) {
		if name, _, _ := strings.Cut(kv, "="); !harnessVar(name) {
			env = append(env, kv)
		}
	}
	return append(env,
		// Not this machine's settings: they may name private proxies and
		// hosts to skip verification for.
		"GOENV=off",
		// No "direct": that would run git against whatever host a go.mod
		// names, with this user's git configuration.
		"GOPROXY=https://proxy.golang.org",
		"GOVCS=*:off",
		"GOSUMDB=sum.golang.org",
		"GOPRIVATE=", "GONOPROXY=", "GONOSUMDB=", "GOINSECURE=",
		// Each module by itself; a go.work is handled apart.
		"GOWORK=off",
	)
}

// prefetch downloads the Go toolchain and modules the checkout asks for into
// the sandbox's cache. It is a help, not a requirement: a failure is logged
// and the review goes on with what the sandbox can reach.
func prefetch(ctx context.Context, repo string, box *sandbox, emit func(kind, text string)) {
	dirs := goModuleDirs(repo)
	if len(dirs) == 0 {
		return
	}
	bin, err := exec.LookPath("go")
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, prefetchTimeout)
	defer cancel()
	emit("phase", fmt.Sprintf("Downloading Go dependencies for %d module(s), before the sandbox", len(dirs)))
	env := prefetchEnv(box)
	run := func(dir string, env []string, args ...string) error {
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir, cmd.Env = dir, env
		killGroup(cmd)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Run(); err != nil {
			if detail := lastLines(strings.TrimSpace(out.String()), 5); detail != "" {
				return fmt.Errorf("%s", detail)
			}
			return err
		}
		return nil
	}
	failed := 0
	for _, dir := range dirs {
		if ctx.Err() != nil {
			break
		}
		if err := run(dir, env, "mod", "download"); err != nil {
			failed++
			rel, _ := filepath.Rel(repo, dir)
			emit("log", truncate(fmt.Sprintf("Could not download the Go dependencies of %s; the review goes on without them:\n%s", filepath.Join(rel, "go.mod"), err), 2000))
		}
	}
	// A workspace can ask for a newer toolchain than any of its modules.
	if info, err := os.Lstat(filepath.Join(repo, "go.work")); err == nil && info.Mode().IsRegular() && ctx.Err() == nil {
		_ = run(repo, append(env[:len(env):len(env)], "GOWORK="), "version")
	}
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		emit("log", fmt.Sprintf("Downloading Go dependencies took longer than %s and was stopped; the review goes on with what is there", prefetchTimeout))
	case failed == 0:
		emit("phase", "Go dependencies downloaded")
	}
}
