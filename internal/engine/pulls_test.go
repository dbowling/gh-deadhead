package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dbowling/gh-deadhead/internal/github"
	"github.com/dbowling/gh-deadhead/internal/gittest"
)

func fakeGH() *github.Fake {
	return &github.Fake{
		Info:  github.RepoInfo{Host: "github.com", Owner: "me", Name: "proj", DefaultBranch: "main"},
		ByRef: map[string][]github.PR{},
	}
}

var epoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// addPR registers a PR under its head name; higher numbers are newer.
func addPR(f *github.Fake, n int, state, head, base, headOID string, commits ...string) *github.PR {
	p := github.PR{Number: n, State: state, HeadRef: head, BaseRef: base, HeadOID: headOID, HeadOwner: "me",
		CreatedAt: epoch.Add(time.Duration(n) * time.Hour), Commits: commits}
	f.ByRef[head] = append(f.ByRef[head], p)
	return &f.ByRef[head][len(f.ByRef[head])-1]
}

func analyzeGH(t *testing.T, e *gittest.Env, f *github.Fake) (*Result, map[string]*Branch) {
	t.Helper()
	res, err := Analyze(context.Background(), Options{Dir: e.Dev, Refresh: true,
		GitHub: func(string) (github.Client, error) { return f, nil }})
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]*Branch{}
	for _, b := range res.Branches {
		m[b.Name] = b
	}
	return res, m
}

// unprovable squash-merges branch so that git alone cannot prove it: a
// reviewer tweak breaks patch-id and a later change to the same line breaks
// merge-tree and the blob check.
func unprovable(e *gittest.Env, branch string, line int) {
	e.Squash(branch, func() { e.Replace(e.Hub, line, "reviewed "+branch) })
	e.HubCommit(func() { e.Replace(e.Hub, line, "later "+branch) }, "later")
}

func TestPRHeadEqualsTip(t *testing.T) {
	e := gittest.New(t)
	sha := e.PushBranch("feat/a", func() { e.Replace(e.Dev, 4, "a") })
	unprovable(e, "feat/a", 4)
	e.DeleteRemote("feat/a")
	want(t, analyze(t, e), "feat/a", GroupNotInMain, LevelNone, "") // git alone

	f := fakeGH()
	addPR(f, 1, "MERGED", "feat/a", "main", sha, sha)
	_, bs := analyzeGH(t, e, f)
	b := want(t, bs, "feat/a", GroupClearly, LevelSafe, "pr-head")
	if b.PR == nil || b.PR.Number != 1 || b.PR.MatchedBy != "head-oid" {
		t.Fatalf("%+v", b.PR)
	}
}

func TestReusedBranchName(t *testing.T) {
	e := gittest.New(t)
	sha := e.PushBranch("bot/update", func() { e.Replace(e.Dev, 4, "v1") })
	unprovable(e, "bot/update", 4)
	f := fakeGH()
	addPR(f, 1, "MERGED", "bot/update", "main", sha, sha)
	addPR(f, 2, "OPEN", "bot/update", "main", "1111111111111111111111111111111111111111")
	_, bs := analyzeGH(t, e, f)
	b := want(t, bs, "bot/update", GroupClearly, LevelSafe, "pr-head")
	if b.PR.Number != 1 || len(b.PRs) != 2 || !hasWarning(b, "2 PRs share") {
		t.Fatalf("pr %+v warnings %v", b.PR, b.Warnings)
	}
}

func TestReusedNameUnrelatedTip(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("bot/update", func() { e.Replace(e.Dev, 4, "new work") })
	f := fakeGH()
	addPR(f, 9, "MERGED", "bot/update", "main", "2222222222222222222222222222222222222222")
	_, bs := analyzeGH(t, e, f)
	b := want(t, bs, "bot/update", GroupNotInMain, LevelNone, "")
	if !strings.Contains(b.Reason, "not part of it") {
		t.Fatal(b.Reason)
	}
}

func hasWarning(b *Branch, sub string) bool {
	for _, w := range b.Warnings {
		if strings.Contains(w, sub) {
			return true
		}
	}
	return false
}

func TestLocalBehindPR(t *testing.T) {
	e := gittest.New(t)
	c1 := e.PushBranch("feat/b", func() { e.Replace(e.Dev, 6, "first") })
	e.Git(e.Hub, "fetch", "-q", "origin")
	e.Git(e.Hub, "checkout", "-q", "-b", "feat/b", "origin/feat/b")
	e.Replace(e.Hub, 6, "second")
	c2 := e.Commit(e.Hub, "suggestion")
	e.Git(e.Hub, "push", "-q", "origin", "feat/b")
	e.Git(e.Hub, "checkout", "-q", "main")
	e.Squash("feat/b", nil)
	e.DeleteRemote("feat/b")
	f := fakeGH()
	addPR(f, 3, "MERGED", "feat/b", "main", c2, c1, c2)
	_, bs := analyzeGH(t, e, f)
	want(t, bs, "feat/b", GroupProbably, LevelBehindRemote, "behind-pr")
}

func TestForcePushedTip(t *testing.T) {
	e := gittest.New(t)
	old := e.PushBranch("feat/fp", func() { e.Replace(e.Dev, 6, "old idea") })
	e.Git(e.Hub, "fetch", "-q", "origin")
	e.Git(e.Hub, "checkout", "-q", "-b", "feat/fp", "origin/main")
	e.Replace(e.Hub, 6, "new idea")
	nw := e.Commit(e.Hub, "rewritten")
	e.Git(e.Hub, "push", "-q", "-f", "origin", "feat/fp")
	e.Git(e.Hub, "checkout", "-q", "main")
	e.Squash("feat/fp", nil)
	e.DeleteRemote("feat/fp")
	f := fakeGH()
	p := addPR(f, 4, "MERGED", "feat/fp", "main", nw, nw)
	p.ForcePushes = []github.ForcePush{{Before: old, After: nw}}
	_, bs := analyzeGH(t, e, f)
	b := want(t, bs, "feat/fp", GroupProbably, LevelRisky, "force-pushed")
	if b.Preselected {
		t.Fatal("risky must not be preselected at the safe threshold")
	}
}

func TestCommitsAfterMerge(t *testing.T) {
	e := gittest.New(t)
	sha := e.PushBranch("feat/after", func() { e.Replace(e.Dev, 4, "a") })
	e.Squash("feat/after", nil)
	e.Git(e.Dev, "checkout", "-q", "feat/after")
	e.Replace(e.Dev, 15, "more")
	e.Commit(e.Dev, "more")
	e.Git(e.Dev, "checkout", "-q", "main")
	f := fakeGH()
	addPR(f, 5, "MERGED", "feat/after", "main", sha, sha)
	_, bs := analyzeGH(t, e, f)
	b := want(t, bs, "feat/after", GroupNotInMain, LevelNone, "")
	if b.Reason != "1 commit(s) after PR #5 merged" {
		t.Fatal(b.Reason)
	}
}

func TestOpenDraftClosedAndNoPR(t *testing.T) {
	e := gittest.New(t)
	f := fakeGH()
	for i, n := range []string{"open", "draft", "closed", "nopr"} {
		sha := e.PushBranch(n, func() { e.Replace(e.Dev, 2+i*3, n) })
		switch n {
		case "open":
			addPR(f, 1, "OPEN", n, "main", sha, sha)
		case "draft":
			addPR(f, 2, "OPEN", n, "main", sha, sha).Draft = true
		case "closed":
			addPR(f, 3, "CLOSED", n, "main", sha, sha)
		}
	}
	_, bs := analyzeGH(t, e, f)
	for n, reason := range map[string]string{
		"open": "open PR #1", "draft": "draft PR #2",
		"closed": "PR #3 was closed without merging", "nopr": "pushed, no PR",
	} {
		b := want(t, bs, n, GroupNotInMain, LevelNone, "")
		if b.Reason != reason {
			t.Errorf("%s: reason %q, want %q", n, b.Reason, reason)
		}
		if b.Selectable || b.Preselected {
			t.Errorf("%s must not be selectable", n)
		}
	}
}

func TestForeignForkPRIgnored(t *testing.T) {
	e := gittest.New(t)
	sha := e.PushBranch("patch-1", func() { e.Replace(e.Dev, 4, "mine") })
	f := fakeGH()
	addPR(f, 1, "MERGED", "patch-1", "main", sha, sha).HeadOwner = "stranger"
	_, bs := analyzeGH(t, e, f)
	b := want(t, bs, "patch-1", GroupNotInMain, LevelNone, "")
	if b.PR != nil || len(b.PRs) != 0 {
		t.Fatalf("%+v", b.PRs)
	}
}

func TestMatchesUpstreamName(t *testing.T) {
	e := gittest.New(t)
	sha := e.PushBranch("remote-name", func() { e.Replace(e.Dev, 4, "a") })
	e.Git(e.Dev, "branch", "-m", "remote-name", "local-name")
	unprovable(e, "remote-name", 4)
	f := fakeGH()
	addPR(f, 1, "MERGED", "remote-name", "main", sha, sha)
	_, bs := analyzeGH(t, e, f)
	want(t, bs, "local-name", GroupClearly, LevelSafe, "pr-head")
}

// stacked builds feat/child on top of feat/parent. The child PR merges into the
// parent; parentFirst decides whether the parent reached main before that.
func stacked(t *testing.T, parentFirst bool) (*gittest.Env, *github.Fake) {
	t.Helper()
	e := gittest.New(t)
	p1 := e.PushBranch("feat/parent", func() { e.Replace(e.Dev, 2, "parent") })
	e.Git(e.Dev, "checkout", "-q", "-b", "feat/child", "feat/parent")
	e.Replace(e.Dev, 9, "child")
	c1 := e.Commit(e.Dev, "child work")
	e.Git(e.Dev, "push", "-q", "-u", "origin", "feat/child")
	e.Git(e.Dev, "checkout", "-q", "main")
	e.Git(e.Dev, "branch", "-q", "-D", "feat/parent") // parent is not local

	mergeChild := func() string {
		e.Git(e.Hub, "fetch", "-q", "origin")
		e.Git(e.Hub, "checkout", "-q", "-B", "feat/parent", "origin/feat/parent")
		e.Git(e.Hub, "merge", "-q", "--squash", "origin/feat/child")
		e.Write(e.Hub, "other.txt", "tweak\n")
		m := e.Commit(e.Hub, "child (#2)")
		e.Git(e.Hub, "push", "-q", "origin", "feat/parent")
		e.Git(e.Hub, "checkout", "-q", "main")
		return m
	}
	f := fakeGH()
	var m, parentHead string
	var parentCommits []string
	if parentFirst {
		e.Squash("feat/parent", nil)
		m = mergeChild()
		parentHead, parentCommits = p1, []string{p1}
	} else {
		m = mergeChild()
		e.Squash("feat/parent", nil)
		parentHead, parentCommits = m, []string{p1, m}
		e.HubCommit(func() { e.Replace(e.Hub, 9, "moved on") }, "later")
	}
	addPR(f, 1, "MERGED", "feat/parent", "main", parentHead, parentCommits...)
	addPR(f, 2, "MERGED", "feat/child", "feat/parent", c1, c1).MergeCommit = m
	return e, f
}

func TestStackedPRReachesBase(t *testing.T) {
	e, f := stacked(t, false)
	_, bs := analyzeGH(t, e, f)
	b := want(t, bs, "feat/child", GroupClearly, LevelSafe, "pr-head")
	if !strings.Contains(b.Evidence[len(b.Evidence)-1].Detail, "stacked on feat/parent") {
		t.Fatalf("%+v", b.Evidence)
	}
}

func TestStackedPRParentNotInBase(t *testing.T) {
	e, f := stacked(t, true)
	_, bs := analyzeGH(t, e, f)
	b := want(t, bs, "feat/child", GroupNotInMain, LevelNone, "")
	if !strings.Contains(b.Reason, "merged into feat/parent, which is not in origin/main yet") {
		t.Fatal(b.Reason)
	}
}

func TestDefaultBranchFromGitHub(t *testing.T) {
	e := gittest.New(t)
	e.HubSync()
	e.Git(e.Hub, "push", "-q", "origin", "main:trunk")
	f := fakeGH()
	f.Info.DefaultBranch = "trunk"
	res, _ := analyzeGH(t, e, f)
	if res.Base != "trunk" || res.BaseRef != "origin/trunk" || !res.PRData {
		t.Fatalf("%+v", res)
	}
}

func TestGitHubFailureFallsBackToGit(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("feat/x", func() { e.Replace(e.Dev, 4, "x") })
	e.MergeCommit("feat/x")
	f := fakeGH()
	f.Err = errors.New("offline")
	res, bs := analyzeGH(t, e, f)
	if res.PRData || len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "offline") {
		t.Fatalf("%+v", res.Warnings)
	}
	want(t, bs, "feat/x", GroupClearly, LevelSafe, "ancestor")
}

func TestPRCacheInGitCommonDir(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("feat/c", func() { e.Replace(e.Dev, 4, "c") })
	f := fakeGH()
	opts := Options{Dir: e.Dev, GitHub: func(string) (github.Client, error) { return f, nil }}
	for range 2 {
		if _, err := Analyze(context.Background(), opts); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.Queries) != 1 {
		t.Fatalf("queries %v", f.Queries)
	}
	if _, err := os.Stat(filepath.Join(e.Dev, ".git", "gh-deadhead", "prs-github.com_me_proj.json")); err != nil {
		t.Fatal(err)
	}
}
