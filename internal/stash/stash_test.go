package stash

import (
	"context"
	"strings"
	"testing"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/gittest"
)

var ctx = context.Background()

func TestParseSubject(t *testing.T) {
	for in, want := range map[string]struct {
		branch string
		auto   bool
	}{
		"WIP on feat/a: 1234abc msg": {"feat/a", false},
		"On main: my note: more":     {"main", false},
		"autostash":                  {"", true},
		"On main: autostash":         {"main", true},
		"WIP on (no branch): 1 x":    {"", false},
		"On second thoughts":         {"", false},
		"hand written":               {"", false},
	} {
		if b, a := ParseSubject(in); b != want.branch || a != want.auto {
			t.Errorf("%q: %q %v", in, b, a)
		}
	}
}

func TestListFlagsAndDiff(t *testing.T) {
	e := gittest.New(t)
	if l, err := List(ctx, e.Dev); err != nil || len(l) != 0 {
		t.Fatal(l, err)
	}
	// Staged, unstaged and untracked, on a branch that is then deleted.
	e.Git(e.Dev, "checkout", "-q", "-b", "feat/gone")
	e.Replace(e.Dev, 3, "staged")
	e.Git(e.Dev, "add", "app.txt")
	e.Write(e.Dev, "other.txt", "unstaged\n")
	e.Write(e.Dev, "new file.txt", "untracked\n")
	e.Git(e.Dev, "stash", "push", "-q", "-u", "-m", "three parts")
	e.Git(e.Dev, "checkout", "-q", "main")
	e.Git(e.Dev, "branch", "-q", "-D", "feat/gone")
	// -u with nothing untracked: an empty third parent. The content is already
	// in the base's history.
	orig := e.Git(e.Dev, "show", "main:other.txt") + "\n"
	e.Write(e.Dev, "other.txt", "landed later\n")
	e.Git(e.Dev, "stash", "push", "-q", "-u")
	e.HubCommit(func() { e.Write(e.Hub, "other.txt", "landed later\n") }, "landed")
	e.HubCommit(func() { e.Write(e.Hub, "other.txt", orig) }, "changed back")

	list, err := List(ctx, e.Dev)
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	res, err := engine.Analyze(ctx, engine.Options{Dir: e.Dev})
	if err != nil {
		t.Fatal(err)
	}
	if list, err = Annotate(ctx, e.Dev, list, res); err != nil {
		t.Fatal(err)
	}
	latest, old := list[0], list[1]
	if latest.Branch != "main" || !latest.OnBase || latest.Untracked || latest.FileCount != 1 || !latest.InBase || latest.BranchDeleted {
		t.Fatalf("latest %+v", latest)
	}
	if old.Branch != "feat/gone" || !old.BranchDeleted || !old.Untracked || old.FileCount != 3 || old.InBase {
		t.Fatalf("old %+v", old)
	}
	parts := map[string]string{}
	for _, f := range old.Files {
		parts[f.Part] = f.Path
		d, err := Diff(ctx, e.Dev, old, f)
		if err != nil || !strings.Contains(d, "+"+map[string]string{Staged: "staged", Unstaged: "unstaged", Untracked: "untracked"}[f.Part]) {
			t.Fatalf("%+v %v\n%s", f, err, d)
		}
	}
	if parts[Staged] != "app.txt" || parts[Unstaged] != "other.txt" || parts[Untracked] != "new file.txt" {
		t.Fatalf("%v", parts)
	}
}
