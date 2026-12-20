package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dbowling/gh-deadhead/internal/gittest"
)

func analyze(t *testing.T, e *gittest.Env) map[string]*Branch {
	t.Helper()
	res, err := Analyze(context.Background(), Options{Dir: e.Dev})
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]*Branch{}
	for _, b := range res.Branches {
		m[b.Name] = b
	}
	return m
}

func want(t *testing.T, bs map[string]*Branch, name string, g Group, l Level, kind string) *Branch {
	t.Helper()
	b := bs[name]
	if b == nil {
		t.Fatalf("branch %s missing", name)
	}
	if b.Group != g || b.Level != l {
		t.Fatalf("%s: got %s/%s (%s), want %s/%s; evidence %+v", name, b.Group, b.Level, b.Reason, g, l, b.Evidence)
	}
	if kind != "" {
		for _, ev := range b.Evidence {
			if ev.Kind == kind {
				return b
			}
		}
		t.Fatalf("%s: no %q evidence in %+v", name, kind, b.Evidence)
	}
	return b
}

func TestMergeCommit(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("feat/a", func() { e.Replace(e.Dev, 2, "a") })
	e.MergeCommit("feat/a")
	want(t, analyze(t, e), "feat/a", GroupClearly, LevelSafe, "ancestor")
}

func TestFastForward(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("feat/ff", func() { e.Replace(e.Dev, 2, "ff") })
	e.FastForward("feat/ff")
	want(t, analyze(t, e), "feat/ff", GroupClearly, LevelSafe, "ancestor")
}

func TestNoCommitsOfItsOwn(t *testing.T) {
	e := gittest.New(t)
	e.Git(e.Dev, "branch", "empty", "origin/main")
	want(t, analyze(t, e), "empty", GroupClearly, LevelSafe, "no-own-commits")
}

func TestRebaseMerge(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("feat/rb", func() { e.Replace(e.Dev, 5, "rb") })
	e.HubCommit(func() { e.Replace(e.Hub, 15, "moved") }, "main moves")
	e.RebaseMerge("feat/rb")
	want(t, analyze(t, e), "feat/rb", GroupClearly, LevelSafe, "rebase-merge")
}

func TestCherryPick(t *testing.T) {
	e := gittest.New(t)
	sha := e.PushBranch("feat/cp", func() { e.Replace(e.Dev, 5, "cp") })
	e.Git(e.Dev, "checkout", "-q", "main")
	e.Git(e.Dev, "pull", "-q")
	e.Replace(e.Dev, 18, "unrelated")
	e.Commit(e.Dev, "unrelated")
	e.Git(e.Dev, "cherry-pick", sha)
	e.Git(e.Dev, "push", "-q", "origin", "main")
	want(t, analyze(t, e), "feat/cp", GroupClearly, LevelSafe, "rebase-merge")
}

func TestSquashUnchangedBase(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("feat/sq", func() { e.Replace(e.Dev, 5, "sq") })
	e.Squash("feat/sq", nil)
	want(t, analyze(t, e), "feat/sq", GroupClearly, LevelSafe, "squash-merge")
}

func TestSquashAfterBaseChangedNearby(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("feat/near", func() { e.Replace(e.Dev, 10, "near") })
	// Base changes a line next to the branch's hunk before the squash, so the
	// squash commit's context differs and patch-id cannot match.
	e.HubCommit(func() { e.Replace(e.Hub, 13, "neighbour") }, "neighbour")
	e.Squash("feat/near", nil)
	b := want(t, analyze(t, e), "feat/near", GroupClearly, LevelSafe, "merge-tree")
	for _, ev := range b.Evidence {
		if ev.Kind == "squash-merge" {
			t.Fatal("patch-id unexpectedly matched; fixture does not exercise merge-tree")
		}
	}
}

func TestRiskyBlobsInHistory(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("feat/risky", func() { e.Replace(e.Dev, 4, "risky") })
	// Squash plus a reviewer tweak elsewhere: patch-id differs. Then base moves
	// the same line on, so merge-tree conflicts.
	e.Squash("feat/risky", func() { e.Write(e.Hub, "other.txt", "tweaked\n") })
	e.HubCommit(func() { e.Replace(e.Hub, 4, "later") }, "later")
	b := want(t, analyze(t, e), "feat/risky", GroupProbably, LevelRisky, "blobs-in-base")
	if len(b.Files) != 1 || b.Files[0].Marker != "~" {
		t.Fatalf("files %+v", b.Files)
	}
}

func TestFileMarkers(t *testing.T) {
	e := gittest.New(t)
	// "=": identical to base now. "!": never existed. Added file also "!".
	e.PushBranch("feat/mark", func() {
		e.Replace(e.Dev, 2, "same-as-base")
		e.Write(e.Dev, "new.txt", "brand new\n")
	})
	e.HubCommit(func() { e.Replace(e.Hub, 2, "same-as-base") }, "independent same change")
	b := analyze(t, e)["feat/mark"]
	got := map[string]string{}
	for _, f := range b.Files {
		got[f.Path] = f.Status + f.Marker
	}
	if got["app.txt"] != "M=" || got["new.txt"] != "A!" {
		t.Fatalf("markers %v", got)
	}
	if b.Group != GroupNotInMain {
		t.Fatalf("group %s", b.Group)
	}
}

func TestBehindRemote(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("feat/br", func() { e.Replace(e.Dev, 6, "first") })
	// Reviewer applies a suggestion on the remote branch; dev fetches it but
	// does not pull; the PR is squash-merged.
	e.Git(e.Hub, "fetch", "-q", "origin")
	e.Git(e.Hub, "checkout", "-q", "-b", "feat/br", "origin/feat/br")
	e.Replace(e.Hub, 6, "second")
	e.Commit(e.Hub, "apply suggestion")
	e.Git(e.Hub, "push", "-q", "origin", "feat/br")
	e.Git(e.Hub, "checkout", "-q", "main")
	e.Squash("feat/br", nil)
	e.Git(e.Dev, "fetch", "-q", "origin")
	b := want(t, analyze(t, e), "feat/br", GroupProbably, LevelBehindRemote, "behind-remote")
	if b.Group != GroupProbably {
		t.Fatal(b.Group)
	}
}

func TestNotInMainVariants(t *testing.T) {
	e := gittest.New(t)
	// never pushed
	e.Git(e.Dev, "checkout", "-q", "-b", "local-only", "origin/main")
	e.Replace(e.Dev, 7, "local")
	e.Commit(e.Dev, "local work")
	e.Git(e.Dev, "checkout", "-q", "main")
	// pushed, no merge
	e.PushBranch("pushed", func() { e.Replace(e.Dev, 8, "pushed") })
	// upstream gone
	e.PushBranch("gone", func() { e.Replace(e.Dev, 9, "gone") })
	e.DeleteRemote("gone")
	bs := analyze(t, e)
	b := want(t, bs, "local-only", GroupNotInMain, LevelNone, "")
	if !strings.Contains(b.Reason, "never pushed") || b.Selectable || b.Preselected {
		t.Fatalf("local-only: %+v", b)
	}
	if b := want(t, bs, "pushed", GroupNotInMain, LevelNone, ""); !strings.Contains(b.Reason, "pushed") || *b.RemoteExists != true {
		t.Fatalf("pushed: %+v", b)
	}
	if b := want(t, bs, "gone", GroupNotInMain, LevelNone, ""); !strings.Contains(b.Reason, "upstream is gone") || *b.RemoteExists {
		t.Fatalf("gone: %+v", b)
	}
}

func TestLocalNameDiffersFromUpstream(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("remote-name", func() { e.Replace(e.Dev, 3, "x") })
	e.Git(e.Dev, "branch", "-m", "remote-name", "local-name")
	e.MergeCommit("remote-name")
	b := want(t, analyze(t, e), "local-name", GroupClearly, LevelSafe, "")
	if b.RemoteBranch != "remote-name" || b.Upstream != "origin/remote-name" {
		t.Fatalf("upstream %q remote %q", b.Upstream, b.RemoteBranch)
	}
}

func TestUpstreamOnBaseIsNoUpstream(t *testing.T) {
	e := gittest.New(t)
	e.Git(e.Dev, "branch", "--track", "tracks-main", "origin/main")
	b := analyze(t, e)["tracks-main"]
	if b.Upstream != "" || b.Group != GroupClearly {
		t.Fatalf("%+v", b)
	}
}

func TestLocalBaseBehindRemote(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("feat/z", func() { e.Replace(e.Dev, 3, "z") })
	e.MergeCommit("feat/z")
	// Local main is stale (never pulled) but we compare against origin/main.
	bs := analyze(t, e)
	want(t, bs, "feat/z", GroupClearly, LevelSafe, "")
	if b := bs["main"]; b == nil || !contains(b.Blockers, "base branch") {
		t.Fatalf("main should be blocked as base: %+v", b)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestCurrentBranchBlocked(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("feat/cur", func() { e.Replace(e.Dev, 3, "c") })
	e.MergeCommit("feat/cur")
	e.Git(e.Dev, "fetch", "-q", "origin")
	e.Git(e.Dev, "checkout", "-q", "feat/cur")
	b := analyze(t, e)["feat/cur"]
	if !contains(b.Blockers, "current branch") || b.Preselected {
		t.Fatalf("%+v", b)
	}
}

func TestWorktrees(t *testing.T) {
	e := gittest.New(t)
	for _, n := range []string{"wt-clean", "wt-dirty", "wt-locked", "wt-untracked"} {
		e.Git(e.Dev, "branch", n, "origin/main") // no commits of their own
	}
	add := func(n string) string {
		p := filepath.Join(e.Root, n)
		e.Git(e.Dev, "worktree", "add", "-q", p, n)
		return p
	}
	add("wt-clean")
	d := add("wt-dirty")
	e.Write(d, "other.txt", "modified\n")
	u := add("wt-untracked")
	e.Write(u, "stray.txt", "x\n")
	add("wt-locked")
	e.Git(e.Dev, "worktree", "lock", filepath.Join(e.Root, "wt-locked"))

	bs := analyze(t, e)
	if b := bs["wt-clean"]; len(b.Blockers) != 0 || b.Worktree == nil || !b.Worktree.Removable || !b.Preselected {
		t.Fatalf("clean: %+v wt=%+v", b, b.Worktree)
	}
	if b := bs["wt-dirty"]; len(b.Blockers) != 1 || b.Worktree.Dirty != 1 || b.Preselected {
		t.Fatalf("dirty: %+v", b)
	}
	if b := bs["wt-untracked"]; len(b.Blockers) != 1 || b.Worktree.Dirty != 1 {
		t.Fatalf("untracked: %+v", b)
	}
	if b := bs["wt-locked"]; len(b.Blockers) != 1 || !b.Worktree.Locked {
		t.Fatalf("locked: %+v", b)
	}
}

func TestWarnings(t *testing.T) {
	e := gittest.New(t)
	// stash on a branch + commits by another author + unpushed commits
	e.Git(e.Dev, "checkout", "-q", "-b", "feat/w", "origin/main")
	e.Replace(e.Dev, 3, "w")
	e.Commit(e.Dev, "mine")
	e.Git(e.Dev, "config", "user.email", "me@example.com")
	e.Replace(e.Dev, 4, "w2")
	e.Git(e.Dev, "add", "-A")
	e.Git(e.Dev, "commit", "-q", "-m", "theirs") // authored by dev@example.com via env
	e.Write(e.Dev, "other.txt", "stash me\n")
	e.Git(e.Dev, "stash", "push", "-q")
	e.Git(e.Dev, "checkout", "-q", "main")
	b := analyze(t, e)["feat/w"]
	var stash, authors bool
	for _, w := range b.Warnings {
		stash = stash || strings.Contains(w, "stash")
		authors = authors || strings.Contains(w, "other authors")
	}
	if !stash || !authors || b.Unpushed != 2 {
		t.Fatalf("warnings %v unpushed %d", b.Warnings, b.Unpushed)
	}
}

func TestUnpushedWarningOnMergedBranch(t *testing.T) {
	e := gittest.New(t)
	e.Git(e.Dev, "checkout", "-q", "-b", "feat/u", "origin/main")
	e.Replace(e.Dev, 3, "u")
	e.Commit(e.Dev, "unpushed")
	e.Git(e.Dev, "checkout", "-q", "main")
	// Same change lands on main by another route (cherry-pick on hub).
	e.HubSync()
	e.Git(e.Hub, "fetch", "-q", e.Dev, "feat/u")
	e.Git(e.Hub, "cherry-pick", "FETCH_HEAD")
	e.Git(e.Hub, "push", "-q", "origin", "main")
	b := want(t, analyze(t, e), "feat/u", GroupClearly, LevelSafe, "rebase-merge")
	if b.Unpushed != 1 || len(b.Warnings) != 1 {
		t.Fatalf("%d %v", b.Unpushed, b.Warnings)
	}
}

func TestAnalyzeIsReadOnly(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("feat/ro", func() { e.Replace(e.Dev, 3, "ro") })
	e.Squash("feat/ro", nil)
	before := e.Git(e.Dev, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads")
	analyze(t, e)
	after := e.Git(e.Dev, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads")
	if before != after {
		t.Fatalf("local branches changed:\n%s\n%s", before, after)
	}
	if _, err := os.Stat(filepath.Join(e.Dev, ".git", "index.lock")); err == nil {
		t.Fatal("left an index lock")
	}
}

func TestParseLevel(t *testing.T) {
	for in, want := range map[string]Level{"safe": LevelSafe, "Behind-Remote": LevelBehindRemote, "risky": LevelRisky} {
		if got, err := ParseLevel(in); err != nil || got != want {
			t.Fatalf("%s: %v %v", in, got, err)
		}
	}
	if _, err := ParseLevel("x"); err == nil {
		t.Fatal("want error")
	}
}
