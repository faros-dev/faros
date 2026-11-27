package runner

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
)

// When a job says the harness may change the code, the harness edits files in
// the checkout and this file works out what it changed. The runner does not
// commit or push: it holds nothing that could. The files go back to the
// control plane, which writes the commit.
//
// The harness is not trusted, and with deep dive neither is anything it ran,
// so what the checkout looks like afterwards is read with care:
//
//   - What the commit contained is listed before the harness starts.
//   - Files are read through an os.Root, so a path that leads out of the
//     checkout through a symbolic link reads nothing: the pull request must
//     not be a way to copy this machine's files into a commit.
//   - Git is asked one thing afterwards, which new files are not ignored, and
//     is asked with the configuration the checkout had before the harness
//     ran: a repository's configuration can name commands for git to run.

const (
	// maxChangedFiles and maxChangeBytes bound a change. It travels in one
	// message, and a change larger than this is not one a reviewer should be
	// making unasked.
	maxChangedFiles = 300
	maxChangeBytes  = 3 << 20
)

// treeEntry is a file of the commit that was checked out.
type treeEntry struct {
	mode string
	sha  string
}

// snapshot is the checkout as it was before the harness ran.
type snapshot struct {
	repo    string
	tracked map[string]treeEntry
	config  []byte
}

// hardenedGit runs git in repo, ignoring the machine's configuration.
func hardenedGit(ctx context.Context, repo string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("git %s failed: %s", args[0], lastLines(strings.TrimSpace(stderr.String()), 3))
	}
	return out, nil
}

// takeSnapshot records what the checked-out commit contains. It must be
// called before the harness runs.
func takeSnapshot(ctx context.Context, repo string) (*snapshot, error) {
	out, err := hardenedGit(ctx, repo, "ls-tree", "-r", "-z", "HEAD")
	if err != nil {
		return nil, err
	}
	s := &snapshot{repo: repo, tracked: map[string]treeEntry{}}
	for _, line := range strings.Split(string(out), "\x00") {
		// <mode> <type> <sha>\t<path>
		meta, path, ok := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 {
			continue
		}
		s.tracked[path] = treeEntry{mode: fields[0], sha: fields[2]}
	}
	if s.config, err = os.ReadFile(filepath.Join(repo, ".git", "config")); err != nil {
		return nil, fmt.Errorf("read the checkout's git configuration: %w", err)
	}
	return s, nil
}

// blobID is the ID git gives a file's content, in the repository's hash.
func blobID(content []byte, hexLen int) string {
	var h hash.Hash = sha1.New()
	if hexLen == 64 {
		h = sha256.New()
	}
	fmt.Fprintf(h, "blob %d\x00", len(content))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

// readEntry reads a path of the checkout as git would store it. ok is false
// for anything that is not a file or a symbolic link, and for a path that
// leaves the checkout.
func readEntry(root *os.Root, path string) (mode string, content []byte, ok bool, err error) {
	name := filepath.FromSlash(path)
	info, err := root.Lstat(name)
	if err != nil {
		// Not there, or behind a link that leads elsewhere.
		return "", nil, false, nil
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := root.Readlink(name)
		if err != nil {
			return "", nil, false, nil
		}
		return "120000", []byte(target), true, nil
	case !info.Mode().IsRegular():
		return "", nil, false, nil
	case info.Size() > maxChangeBytes:
		return "", nil, false, fmt.Errorf("%s is too large to be part of a change", path)
	}
	f, err := root.Open(name)
	if err != nil {
		return "", nil, false, nil
	}
	defer f.Close()
	if content, err = io.ReadAll(io.LimitReader(f, maxChangeBytes+1)); err != nil {
		return "", nil, false, fmt.Errorf("read %s: %w", path, err)
	}
	mode = "100644"
	if info.Mode().Perm()&0o111 != 0 {
		mode = "100755"
	}
	return mode, content, true, nil
}

// changes returns how the checkout differs from the commit that was checked
// out: files that changed, appeared (unless ignored) or are gone.
func (s *snapshot) changes(ctx context.Context) ([]*reagentv1.FileChange, error) {
	gitDir := filepath.Join(s.repo, ".git")
	if info, err := os.Lstat(gitDir); err != nil || !info.IsDir() {
		return nil, errors.New("the checkout's .git directory was replaced during the run")
	}
	// Whatever was done to the repository's configuration is undone before
	// git is asked anything.
	config := filepath.Join(gitDir, "config")
	if err := os.Remove(config); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("restore the checkout's git configuration: %w", err)
	}
	if err := os.WriteFile(config, s.config, 0o600); err != nil {
		return nil, fmt.Errorf("restore the checkout's git configuration: %w", err)
	}
	root, err := os.OpenRoot(s.repo)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	var out []*reagentv1.FileChange
	total := 0
	add := func(c *reagentv1.FileChange) error {
		total += len(c.Content)
		if len(out) == maxChangedFiles || total > maxChangeBytes {
			return fmt.Errorf("the change is too large: more than %d files or %d MB", maxChangedFiles, maxChangeBytes>>20)
		}
		out = append(out, c)
		return nil
	}

	paths := make([]string, 0, len(s.tracked))
	for p := range s.tracked {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		was := s.tracked[p]
		if was.mode == "160000" {
			// A submodule: not a file, and not something to change here.
			continue
		}
		mode, content, ok, err := readEntry(root, p)
		switch {
		case err != nil:
			return nil, err
		case !ok:
			err = add(&reagentv1.FileChange{Path: p, Deleted: true})
		case mode != was.mode || blobID(content, len(was.sha)) != was.sha:
			err = add(&reagentv1.FileChange{Path: p, Content: content, Mode: mode})
		}
		if err != nil {
			return nil, err
		}
	}

	listed, err := hardenedGit(ctx, s.repo, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	for _, p := range strings.Split(string(listed), "\x00") {
		if _, known := s.tracked[p]; known || p == "" || p == ".git" || strings.HasPrefix(p, ".git/") {
			continue
		}
		mode, content, ok, err := readEntry(root, p)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if err := add(&reagentv1.FileChange{Path: p, Content: content, Mode: mode}); err != nil {
			return nil, err
		}
	}
	return out, nil
}
