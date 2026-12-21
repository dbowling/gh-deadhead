package prune

import (
	"strings"
	"testing"
	"time"

	"github.com/dbowling/gh-deadhead/internal/gittest"
)

// three stashes, returned newest first as git lists them.
func threeStashes(t *testing.T) (*gittest.Env, []string) {
	t.Helper()
	e := gittest.New(t)
	for _, n := range []string{"one", "two", "three"} {
		e.Write(e.Dev, "other.txt", n+"\n")
		e.Write(e.Dev, n+".txt", "untracked\n")
		e.Git(e.Dev, "stash", "push", "-q", "-u", "-m", n)
	}
	return e, stashed(e)
}

func stashed(e *gittest.Env) []string {
	return strings.Fields(e.Git(e.Dev, "stash", "list", "--format=%H"))
}

func TestDropBySHAAndRestore(t *testing.T) {
	e, shas := threeStashes(t)
	// A new stash arrives after listing: every index shifts by one.
	e.Write(e.Dev, "other.txt", "late\n")
	e.Git(e.Dev, "stash", "push", "-q", "-m", "late")
	rep, err := DropStashes(ctx, e.Dev, []string{shas[0], shas[2], "0123456789abcdef"})
	if err != nil || len(rep.Dropped) != 2 || len(rep.Failed) != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	left := stashed(e)
	if len(left) != 2 || left[1] != shas[1] {
		t.Fatalf("wrong stashes dropped: %v", left)
	}
	entries, _ := ReadLog(ctx, e.Dev)
	oldest, err := Find(entries, "stash:"+shas[2][:12], false)
	if err != nil || e.Git(e.Dev, "rev-parse", oldest.Ref) != shas[2] || !strings.HasSuffix(oldest.Message, "one") {
		t.Fatalf("%+v %v", oldest, err)
	}
	if err := Restore(ctx, e.Dev, oldest); err != nil {
		t.Fatal(err)
	}
	if got := stashed(e); len(got) != 3 || got[0] != shas[2] {
		t.Fatal(got)
	}
	e.Git(e.Dev, "stash", "pop", "-q")
	if e.Git(e.Dev, "status", "--porcelain") == "" {
		t.Fatal("restored stash should apply, untracked files included")
	}
	if err := Restore(ctx, e.Dev, entries[0]); err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, e.Dev, entries[0]); err == nil {
		t.Fatal("restored the same stash twice")
	}
	if n, err := Purge(ctx, e.Dev, 90, time.Now().Add(91*24*time.Hour)); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}

func TestDropAllStashes(t *testing.T) {
	e, shas := threeStashes(t)
	rep, err := DropStashes(ctx, e.Dev, shas)
	if err != nil || len(rep.Dropped) != 3 || len(stashed(e)) != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
}
