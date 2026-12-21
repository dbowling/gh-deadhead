// Package gittest builds throwaway repositories for tests: a bare "origin", a
// "hub" clone that plays the part of GitHub merging PRs, and a "dev" clone that
// is the repository under test.
package gittest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Env is a fixture with three repositories.
type Env struct {
	T      *testing.T
	Root   string
	Origin string // bare
	Hub    string // server-side clone: merges PRs, pushes to origin
	Dev    string // developer clone under test
	tick   int
}

// New creates the fixture. origin/main has one commit with a 20-line app.txt.
func New(t *testing.T) *Env {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &Env{T: t, Root: root,
		Origin: filepath.Join(root, "origin.git"),
		Hub:    filepath.Join(root, "hub"),
		Dev:    filepath.Join(root, "dev")}
	e.Git(root, "init", "-q", "--bare", "-b", "main", e.Origin)
	e.Git(root, "clone", "-q", e.Origin, e.Hub)
	var b strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	e.Write(e.Hub, "app.txt", b.String())
	e.Write(e.Hub, "other.txt", "other\n")
	e.Commit(e.Hub, "initial")
	e.Git(e.Hub, "push", "-q", "origin", "main")
	e.Git(root, "clone", "-q", e.Origin, e.Dev)
	// The code under test reads the real config, so pin an identity in the clone.
	e.Git(e.Dev, "config", "user.email", "dev@example.com")
	e.Git(e.Dev, "config", "user.name", "Dev")
	return e
}

// Git runs git in dir and returns trimmed stdout; it fails the test on error.
func (e *Env) Git(dir string, args ...string) string {
	e.T.Helper()
	out, err := e.TryGit(dir, args...)
	if err != nil {
		e.T.Fatalf("git %s (in %s): %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return out
}

// TryGit runs git and returns combined output and the error.
func (e *Env) TryGit(dir string, args ...string) (string, error) {
	e.tick++
	ts := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(e.tick) * time.Minute).Format(time.RFC3339)
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=Dev", "GIT_AUTHOR_EMAIL=dev@example.com",
		"GIT_COMMITTER_NAME=Dev", "GIT_COMMITTER_EMAIL=dev@example.com",
		"GIT_AUTHOR_DATE="+ts, "GIT_COMMITTER_DATE="+ts,
		"GIT_EDITOR=true", "LC_ALL=C")
	out, err := c.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// Write writes a file under dir.
func (e *Env) Write(dir, name, content string) {
	e.T.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.T.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		e.T.Fatal(err)
	}
}

// Commit stages everything and commits, returning the new SHA.
func (e *Env) Commit(dir, msg string) string {
	e.T.Helper()
	e.Git(dir, "add", "-A")
	e.Git(dir, "commit", "-q", "-m", msg)
	return e.Git(dir, "rev-parse", "HEAD")
}

// Replace edits one line of app.txt (1-based) in dir.
func (e *Env) Replace(dir string, line int, text string) {
	e.T.Helper()
	p := filepath.Join(dir, "app.txt")
	b, err := os.ReadFile(p)
	if err != nil {
		e.T.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	lines[line-1] = text
	e.Write(dir, "app.txt", strings.Join(lines, "\n"))
}

// PushBranch creates branch from origin/main in Dev, applies edit, commits,
// pushes with upstream tracking, and returns to main. It returns the tip.
func (e *Env) PushBranch(name string, edit func()) string {
	e.T.Helper()
	e.Git(e.Dev, "fetch", "-q", "origin")
	e.Git(e.Dev, "checkout", "-q", "-b", name, "origin/main")
	edit()
	sha := e.Commit(e.Dev, "work on "+name)
	e.Git(e.Dev, "push", "-q", "-u", "origin", name)
	e.Git(e.Dev, "checkout", "-q", "main")
	return sha
}

// HubSync resets the hub clone to origin/main.
func (e *Env) HubSync() {
	e.T.Helper()
	e.Git(e.Hub, "fetch", "-q", "origin")
	e.Git(e.Hub, "checkout", "-q", "main")
	e.Git(e.Hub, "reset", "-q", "--hard", "origin/main")
}

// HubCommit commits a new change on main on the server side and pushes.
func (e *Env) HubCommit(edit func(), msg string) {
	e.T.Helper()
	e.HubSync()
	edit()
	e.Commit(e.Hub, msg)
	e.Git(e.Hub, "push", "-q", "origin", "main")
}

// MergeCommit merges origin/<branch> into main with a merge commit.
func (e *Env) MergeCommit(branch string) {
	e.T.Helper()
	e.HubSync()
	e.Git(e.Hub, "merge", "-q", "--no-ff", "-m", "Merge "+branch, "origin/"+branch)
	e.Git(e.Hub, "push", "-q", "origin", "main")
}

// FastForward fast-forwards main to origin/<branch>.
func (e *Env) FastForward(branch string) {
	e.T.Helper()
	e.HubSync()
	e.Git(e.Hub, "merge", "-q", "--ff-only", "origin/"+branch)
	e.Git(e.Hub, "push", "-q", "origin", "main")
}

// Squash squash-merges origin/<branch>. extra, when set, edits the tree before
// the squash commit is made (a reviewer's tweak applied at merge time).
func (e *Env) Squash(branch string, extra func()) {
	e.T.Helper()
	e.HubSync()
	e.Git(e.Hub, "fetch", "-q", "origin")
	e.Git(e.Hub, "merge", "-q", "--squash", "origin/"+branch)
	if extra != nil {
		extra()
	}
	e.Git(e.Hub, "add", "-A")
	e.Git(e.Hub, "commit", "-q", "-m", "Squash "+branch)
	e.Git(e.Hub, "push", "-q", "origin", "main")
}

// RebaseMerge cherry-picks origin/<branch>'s commits onto main.
func (e *Env) RebaseMerge(branch string) {
	e.T.Helper()
	e.HubSync()
	e.Git(e.Hub, "cherry-pick", "origin/main..origin/"+branch)
	e.Git(e.Hub, "push", "-q", "origin", "main")
}

// DeleteRemote deletes a branch on origin.
func (e *Env) DeleteRemote(branch string) {
	e.T.Helper()
	e.Git(e.Dev, "push", "-q", "origin", ":refs/heads/"+branch)
}
