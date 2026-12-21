package main

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/dbowling/gh-deadhead/internal/github"
	"github.com/dbowling/gh-deadhead/internal/gittest"
)

func merged(t *testing.T) *gittest.Env {
	t.Helper()
	e := gittest.New(t)
	e.PushBranch("feat/a", func() { e.Replace(e.Dev, 3, "a") })
	e.Squash("feat/a", nil)
	return e
}

func exec(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := run(context.Background(), args, &out, &errb)
	return code, out.String(), errb.String()
}

func hasBranch(e *gittest.Env) bool {
	_, err := e.TryGit(e.Dev, "show-ref", "--verify", "--quiet", "refs/heads/feat/a")
	return err == nil
}

func fakeTTY(t *testing.T, tty bool, input string) {
	t.Helper()
	oldIn, oldTTY := stdin, interactive
	var r io.Reader = strings.NewReader(input)
	stdin, interactive = r, func() bool { return tty }
	t.Cleanup(func() { stdin, interactive = oldIn, oldTTY })
}

func TestPruneConfirmation(t *testing.T) {
	e := merged(t)
	base := []string{"prune", "--no-github", "-C", e.Dev}

	code, out, _ := exec(append(base, "--dry-run")...)
	if code != exitOK || !strings.Contains(out, "feat/a") || !hasBranch(e) {
		t.Fatalf("dry run: %d %s", code, out)
	}
	fakeTTY(t, false, "y\n")
	code, _, errs := exec(base...)
	if code != exitUnconfirmed || !strings.Contains(errs, "--yes") || !hasBranch(e) {
		t.Fatalf("no tty: %d %s", code, errs)
	}
	fakeTTY(t, true, "n\n")
	if code, _, _ := exec(base...); code != exitUnconfirmed || !hasBranch(e) {
		t.Fatalf("declined: %d", code)
	}
	fakeTTY(t, true, "y\n")
	if code, out, errs := exec(base...); code != exitOK || hasBranch(e) {
		t.Fatalf("accepted: %d %s %s", code, out, errs)
	}
}

func TestPruneYesAndUndo(t *testing.T) {
	e := merged(t)
	fakeTTY(t, false, "")
	code, out, errs := exec("prune", "--no-github", "--yes", "-C", e.Dev)
	if code != exitOK || hasBranch(e) || !strings.Contains(out, "gh deadhead undo feat/a") {
		t.Fatalf("%d %s %s", code, out, errs)
	}
	if _, out, _ := exec("undo", "-C", e.Dev); !strings.Contains(out, "  1  ") || !strings.Contains(out, "feat/a") {
		t.Fatalf("list: %s", out)
	}
	if code, out, errs := exec("undo", "-C", e.Dev, "1"); code != exitOK || !hasBranch(e) {
		t.Fatalf("restore: %d %s %s", code, out, errs)
	}
	if code, _, errs := exec("undo", "-C", e.Dev, "nope"); code != exitError || !strings.Contains(errs, "no undo entry") {
		t.Fatalf("%d %s", code, errs)
	}
	if code, out, _ := exec("undo", "--purge", "-C", e.Dev); code != exitOK || !strings.Contains(out, "purged 0") {
		t.Fatalf("%d %s", code, out)
	}
}

func TestPruneUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"prune", "--confidence", "x"}, {"prune", "extra"}, {"undo", "--purge", "name"}} {
		if code, _, _ := exec(args...); code != exitUsage {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

func fakeGitHub(t *testing.T) {
	t.Helper()
	old := newGitHub
	newGitHub = func(string) (github.Client, error) {
		return &github.Fake{Info: github.RepoInfo{Owner: "me", Name: "proj", DefaultBranch: "main"}}, nil
	}
	t.Cleanup(func() { newGitHub = old })
}

func onOrigin(e *gittest.Env) bool {
	_, err := e.TryGit(e.Origin, "show-ref", "--verify", "--quiet", "refs/heads/feat/a")
	return err == nil
}

func TestPruneRemoteHasItsOwnQuestion(t *testing.T) {
	fakeGitHub(t)
	e := merged(t)
	fakeTTY(t, true, "y\nn\n")
	code, out, errs := exec("prune", "--remote", "-C", e.Dev)
	if code != exitOK || hasBranch(e) || !onOrigin(e) || !strings.Contains(out, "keeping the remote") {
		t.Fatalf("%d %s %s", code, out, errs)
	}
}

func TestPruneRemoteAndRestore(t *testing.T) {
	fakeGitHub(t)
	e := merged(t)
	code, out, errs := exec("prune", "--remote", "--yes", "-C", e.Dev)
	if code != exitOK || onOrigin(e) {
		t.Fatalf("%d %s %s", code, out, errs)
	}
	if code, out, errs := exec("undo", "--remote", "-C", e.Dev, "feat/a"); code != exitOK || !onOrigin(e) {
		t.Fatalf("%d %s %s", code, out, errs)
	}
}

func TestPruneRemoteWithoutGitHubKeepsIt(t *testing.T) {
	e := merged(t)
	code, out, _ := exec("prune", "--remote", "--yes", "--no-github", "-C", e.Dev)
	if code != exitOK || hasBranch(e) || !onOrigin(e) || !strings.Contains(out, "GitHub is unavailable") {
		t.Fatalf("%d %s", code, out)
	}
}

func TestRemoteNameFlagAndAlias(t *testing.T) {
	e := merged(t)
	for _, flag := range []string{"--remote-name", "--remote"} {
		if code, _, errs := exec("list", "--no-github", "-C", e.Dev, flag, "origin"); code != exitOK {
			t.Fatalf("%s: %d %s", flag, code, errs)
		}
	}
}
