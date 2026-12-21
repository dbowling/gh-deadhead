package main

import (
	"strings"
	"testing"

	"github.com/dbowling/gh-deadhead/internal/gittest"
)

func stashRepo(t *testing.T) *gittest.Env {
	t.Helper()
	e := gittest.New(t)
	for _, n := range []string{"first", "second \x1b[31mred"} {
		e.Write(e.Dev, "other.txt", n+"\n")
		e.Git(e.Dev, "stash", "push", "-q", "-m", n)
	}
	return e
}

func count(e *gittest.Env) int {
	return len(strings.Fields(e.Git(e.Dev, "stash", "list", "--format=%H")))
}

func TestStashListShowDrop(t *testing.T) {
	e := stashRepo(t)
	args := func(a ...string) []string { return append(a, "--no-github", "-C", e.Dev) }
	code, out, errs := exec(args("stash", "list")...)
	if code != exitOK || !strings.Contains(out, "made on base") || strings.Contains(out, "\x1b") {
		t.Fatalf("%d %q %s", code, out, errs)
	}
	for _, a := range [][]string{{"stash"}, {"stash", "list", "--json"}, {"stash", "list", "--group", "--sort", "branch"}, {"stash", "show", "1", "--diff"}} {
		if code, out, errs := exec(args(a...)...); code != exitOK || out == "" {
			t.Fatalf("%v: %d %s", a, code, errs)
		}
	}
	for _, a := range [][]string{{"stash", "nope"}, {"stash", "drop"}, {"stash", "show"}, {"stash", "list", "--sort", "size"}} {
		if code, _, _ := exec(args(a...)...); code != exitUsage {
			t.Fatalf("%v: %d", a, code)
		}
	}
	if code, _, _ := exec(args("stash", "drop", "9")...); code != exitError {
		t.Fatal(code)
	}
	if code, _, _ := exec(args("stash", "drop", "0", "--dry-run")...); code != exitOK || count(e) != 2 {
		t.Fatal(code)
	}
	fakeTTY(t, false, "")
	if code, _, _ := exec(args("stash", "drop", "0")...); code != exitUnconfirmed || count(e) != 2 {
		t.Fatal(code)
	}
	fakeTTY(t, true, "n\n")
	if code, _, _ := exec(args("stash", "drop", "0")...); code != exitUnconfirmed || count(e) != 2 {
		t.Fatal(code)
	}
	sha := e.Git(e.Dev, "rev-parse", "stash@{1}")
	if code, out, errs := exec(args("stash", "drop", sha[:8], "--yes")...); code != exitOK || count(e) != 1 {
		t.Fatalf("%d %s %s", code, out, errs)
	}
	if code, out, errs := exec("undo", "-C", e.Dev, "stash:"+sha[:12]); code != exitOK || count(e) != 2 {
		t.Fatalf("%d %s %s", code, out, errs)
	}
	if _, out, _ := exec("undo", "-C", e.Dev); !strings.Contains(out, "first") {
		t.Fatal(out)
	}
}
