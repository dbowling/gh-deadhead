package prune

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/gittest"
)

var ctx = context.Background()

// squashed returns a fixture with a squash-merged branch feat/a.
func squashed(t *testing.T) (*gittest.Env, string) {
	t.Helper()
	e := gittest.New(t)
	sha := e.PushBranch("feat/a", func() { e.Replace(e.Dev, 3, "a") })
	e.Squash("feat/a", nil)
	return e, sha
}

func analyze(t *testing.T, e *gittest.Env, names ...string) (*engine.Result, Plan) {
	t.Helper()
	res, err := engine.Analyze(ctx, engine.Options{Dir: e.Dev})
	if err != nil {
		t.Fatal(err)
	}
	return res, Build(ctx, e.Dev, res, names)
}

func exists(e *gittest.Env, ref string) bool {
	_, err := e.TryGit(e.Dev, "show-ref", "--verify", "--quiet", ref)
	return err == nil
}

func execute(t *testing.T, e *gittest.Env, res *engine.Result, p Plan) Report {
	t.Helper()
	rep, err := Execute(ctx, e.Dev, res, p)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func wantRefused(t *testing.T, e *gittest.Env, rep Report, branch, reason string) {
	t.Helper()
	if len(rep.Deleted) != 0 || len(rep.Failed) != 1 || !strings.Contains(rep.Failed[0].Reason, reason) {
		t.Fatalf("report %+v, want refusal containing %q", rep, reason)
	}
	if !exists(e, "refs/heads/"+branch) {
		t.Fatalf("%s was deleted", branch)
	}
	if out := e.Git(e.Dev, "for-each-ref", "refs/gh-deadhead"); out != "" {
		t.Fatalf("left undo refs behind: %s", out)
	}
}

func TestDeleteAndRestore(t *testing.T) {
	e, sha := squashed(t)
	e.Git(e.Dev, "config", "branch.feat/a.rebase", "true")
	res, p := analyze(t, e, "feat/a")
	rep := execute(t, e, res, p)
	if len(rep.Deleted) != 1 || len(rep.Failed) != 0 || exists(e, "refs/heads/feat/a") {
		t.Fatalf("%+v", rep)
	}
	entry := rep.Deleted[0]
	if got := e.Git(e.Dev, "rev-parse", entry.Ref); got != sha {
		t.Fatalf("undo ref at %s, want %s", got, sha)
	}
	entries, err := ReadLog(ctx, e.Dev)
	if err != nil || len(entries) != 1 || entries[0].SHA != sha || entries[0].Name != "feat/a" {
		t.Fatalf("%+v %v", entries, err)
	}

	found, err := Find(entries, "feat/a", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := Restore(ctx, e.Dev, found); err != nil {
		t.Fatal(err)
	}
	if got := e.Git(e.Dev, "rev-parse", "feat/a"); got != sha {
		t.Fatalf("restored at %s", got)
	}
	for key, want := range map[string]string{"remote": "origin", "merge": "refs/heads/feat/a", "rebase": "true"} {
		if got := e.Git(e.Dev, "config", "branch.feat/a."+key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if err := Restore(ctx, e.Dev, found); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("restore over existing branch: %v", err)
	}
	// Deleting the restored branch again must not collide with the old ref.
	res, p = analyze(t, e, "feat/a")
	if rep := execute(t, e, res, p); len(rep.Deleted) != 1 {
		t.Fatalf("%+v", rep)
	}
}

func TestBuildSkipsUnmergedAndBlocked(t *testing.T) {
	e, _ := squashed(t)
	e.PushBranch("wip", func() { e.Replace(e.Dev, 9, "wip") })
	_, p := analyze(t, e, "feat/a", "wip", "main", "ghost")
	if len(p.Items) != 1 || p.Items[0].Name != "feat/a" || len(p.Skipped) != 3 {
		t.Fatalf("%+v", p)
	}
}

func TestRefusesBranchThatMoved(t *testing.T) {
	e, _ := squashed(t)
	res, p := analyze(t, e, "feat/a")
	e.Git(e.Dev, "checkout", "-q", "feat/a")
	e.Replace(e.Dev, 12, "new work")
	e.Commit(e.Dev, "after analysis")
	e.Git(e.Dev, "checkout", "-q", "main")
	wantRefused(t, e, execute(t, e, res, p), "feat/a", "moved")
}

func TestRefusesBranchThatBecameCurrent(t *testing.T) {
	e, _ := squashed(t)
	res, p := analyze(t, e, "feat/a")
	e.Git(e.Dev, "checkout", "-q", "feat/a")
	wantRefused(t, e, execute(t, e, res, p), "feat/a", "current branch")
}

func TestRefusesWhenBaseRewritten(t *testing.T) {
	e, _ := squashed(t)
	res, p := analyze(t, e, "feat/a")
	e.Git(e.Dev, "update-ref", "refs/remotes/origin/main", res.BaseSHA+"~1")
	if _, err := Execute(ctx, e.Dev, res, p); err == nil || !strings.Contains(err.Error(), "rewritten") {
		t.Fatalf("err %v", err)
	}
	if !exists(e, "refs/heads/feat/a") {
		t.Fatal("deleted")
	}
}

func worktree(t *testing.T, e *gittest.Env) string {
	t.Helper()
	wt := filepath.Join(e.Root, "wt")
	e.Git(e.Dev, "worktree", "add", "-q", wt, "feat/a")
	return wt
}

func TestRemovesCleanWorktree(t *testing.T) {
	e, _ := squashed(t)
	wt := worktree(t, e)
	res, p := analyze(t, e, "feat/a")
	if len(p.Worktrees()) != 1 {
		t.Fatalf("%+v", p)
	}
	rep := execute(t, e, res, p)
	if len(rep.Deleted) != 1 || rep.Deleted[0].Worktree != wt {
		t.Fatalf("%+v", rep)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatal("worktree still there")
	}
}

func TestCountsIgnoredFiles(t *testing.T) {
	e, _ := squashed(t)
	wt := worktree(t, e)
	e.Write(e.Dev, ".git/info/exclude", "*.env\n")
	e.Write(wt, "local.env", "SECRET=1\n")
	_, p := analyze(t, e, "feat/a")
	if len(p.Items) != 1 || p.Items[0].Ignored != 1 {
		t.Fatalf("%+v", p)
	}
}

func TestRefusesWorktreeThatChanged(t *testing.T) {
	cases := map[string]struct {
		change func(e *gittest.Env, wt string)
		reason string
	}{
		"dirty":     {func(e *gittest.Env, wt string) { e.Write(wt, "other.txt", "edit\n") }, "uncommitted"},
		"untracked": {func(e *gittest.Env, wt string) { e.Write(wt, "new.txt", "x\n") }, "uncommitted"},
		"locked":    {func(e *gittest.Env, wt string) { e.Git(e.Dev, "worktree", "lock", wt) }, "locked"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e, _ := squashed(t)
			wt := worktree(t, e)
			res, p := analyze(t, e, "feat/a")
			c.change(e, wt)
			wantRefused(t, e, execute(t, e, res, p), "feat/a", c.reason)
			if _, err := os.Stat(wt); err != nil {
				t.Fatal("worktree removed")
			}
		})
	}
}

func TestRefusesWorktreeAddedAfterConfirmation(t *testing.T) {
	e, _ := squashed(t)
	res, p := analyze(t, e, "feat/a")
	worktree(t, e)
	wantRefused(t, e, execute(t, e, res, p), "feat/a", "not part of the confirmation")
}

func TestPurge(t *testing.T) {
	e, _ := squashed(t)
	res, p := analyze(t, e, "feat/a")
	rep := execute(t, e, res, p)
	if n, err := Purge(ctx, e.Dev, 90, time.Now()); err != nil || n != 0 {
		t.Fatalf("recent entry purged: %d %v", n, err)
	}
	n, err := Purge(ctx, e.Dev, 90, time.Now().Add(91*24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if exists(e, rep.Deleted[0].Ref) {
		t.Fatal("ref survived")
	}
	if entries, _ := ReadLog(ctx, e.Dev); len(entries) != 0 {
		t.Fatalf("%+v", entries)
	}
}

func TestRestoreIgnoresForeignConfigKeys(t *testing.T) {
	e, sha := squashed(t)
	err := Restore(ctx, e.Dev, Entry{Name: "back", SHA: sha, Config: []ConfigEntry{{Key: "core.pager", Value: "evil"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.TryGit(e.Dev, "config", "--local", "core.pager"); err == nil {
		t.Fatal("unrelated config was written from the log")
	}
}
