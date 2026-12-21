package prune

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/github"
	"github.com/dbowling/gh-deadhead/internal/gittest"
)

func fake() *github.Fake {
	return &github.Fake{Info: github.RepoInfo{Host: "github.com", Owner: "me", Name: "proj", DefaultBranch: "main"}}
}

func plan(t *testing.T, e *gittest.Env, f *github.Fake, names ...string) (*engine.Result, Plan) {
	t.Helper()
	opts := engine.Options{Dir: e.Dev, Refresh: true}
	if f != nil {
		opts.GitHub = func(string) (github.Client, error) { return f, nil }
	}
	res, err := engine.Analyze(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	return res, AddRemote(ctx, e.Dev, res, Build(ctx, e.Dev, res, names), engine.LevelSafe)
}

func onOrigin(e *gittest.Env, branch string) string {
	out, _ := e.TryGit(e.Origin, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return out
}

func kept(t *testing.T, p Plan, reason string) {
	t.Helper()
	if len(p.Remote) != 0 || len(p.RemoteSkipped) != 1 || !strings.Contains(p.RemoteSkipped[0].Reason, reason) {
		t.Fatalf("remote %+v skipped %+v, want %q", p.Remote, p.RemoteSkipped, reason)
	}
}

func TestDeleteRemoteAndRestore(t *testing.T) {
	e, sha := squashed(t)
	res, p := plan(t, e, fake(), "feat/a")
	if len(p.Remote) != 1 || p.Remote[0].SHA != sha {
		t.Fatalf("%+v", p)
	}
	rep := execute(t, e, res, p)
	if len(rep.DeletedRemote) != 1 || len(rep.FailedRemote) != 0 || onOrigin(e, "feat/a") != "" {
		t.Fatalf("%+v", rep)
	}
	entries, _ := ReadLog(ctx, e.Dev)
	if len(entries) != 2 {
		t.Fatalf("%+v", entries)
	}
	remote, err := Find(entries, "feat/a", true)
	if err != nil || remote.Kind != KindRemote || e.Git(e.Dev, "rev-parse", remote.Ref) != sha {
		t.Fatalf("%+v %v", remote, err)
	}
	if local, _ := Find(entries, "feat/a", false); local.Kind != KindBranch {
		t.Fatalf("name should find the local entry: %+v", local)
	}
	if err := Restore(ctx, e.Dev, remote); err != nil {
		t.Fatal(err)
	}
	if onOrigin(e, "feat/a") != sha {
		t.Fatal("not restored")
	}
	// Restoring must never move a branch that exists again.
	e.Git(e.Origin, "update-ref", "refs/heads/feat/a", "refs/heads/main")
	if err := Restore(ctx, e.Dev, remote); err == nil {
		t.Fatal("overwrote an existing remote branch")
	}
	// Both kinds of ref are purged.
	if n, err := Purge(ctx, e.Dev, 90, time.Now().Add(91*24*time.Hour)); err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
}

func TestLeaseProtectsNewerPush(t *testing.T) {
	e, _ := squashed(t)
	res, p := plan(t, e, fake(), "feat/a")
	// Someone pushes after the confirmation.
	e.Git(e.Hub, "fetch", "-q", "origin")
	e.Git(e.Hub, "checkout", "-q", "-B", "feat/a", "origin/feat/a")
	e.Write(e.Hub, "other.txt", "late\n")
	late := e.Commit(e.Hub, "late push")
	e.Git(e.Hub, "push", "-q", "origin", "feat/a")
	rep := execute(t, e, res, p)
	if len(rep.DeletedRemote) != 0 || len(rep.FailedRemote) != 1 || onOrigin(e, "feat/a") != late {
		t.Fatalf("%+v origin %s", rep, onOrigin(e, "feat/a"))
	}
	entries, _ := ReadLog(ctx, e.Dev)
	if len(entries) != 1 { // only the local deletion
		t.Fatalf("%+v", entries)
	}
	if out := e.Git(e.Dev, "for-each-ref", "refs/gh-deadhead"); strings.Contains(out, "-remote/") {
		t.Fatalf("left a remote undo ref: %s", out)
	}
}

func TestRemoteKept(t *testing.T) {
	t.Run("open PR or protection", func(t *testing.T) {
		e, _ := squashed(t)
		f := fake()
		f.Blocked = map[string][]string{"feat/a": {"open PR #4 is based on it"}}
		res, p := plan(t, e, f, "feat/a")
		kept(t, p, "open PR #4")
		if rep := execute(t, e, res, p); len(rep.Deleted) != 1 || onOrigin(e, "feat/a") == "" {
			t.Fatalf("local goes, remote stays: %+v", rep)
		}
	})
	t.Run("blocked after confirmation", func(t *testing.T) {
		e, _ := squashed(t)
		f := fake()
		res, p := plan(t, e, f, "feat/a")
		f.Blocked = map[string][]string{"feat/a": {"open PR #5 uses it as its head"}}
		rep := execute(t, e, res, p)
		if len(rep.DeletedRemote) != 0 || onOrigin(e, "feat/a") == "" {
			t.Fatalf("%+v", rep)
		}
	})
	t.Run("GitHub failing at delete time", func(t *testing.T) {
		e, _ := squashed(t)
		f := fake()
		res, p := plan(t, e, f, "feat/a")
		f.Err = errors.New("offline")
		rep := execute(t, e, res, p)
		if len(rep.DeletedRemote) != 0 || onOrigin(e, "feat/a") == "" {
			t.Fatalf("%+v", rep)
		}
	})
	t.Run("no GitHub", func(t *testing.T) {
		e, _ := squashed(t)
		_, p := plan(t, e, nil, "feat/a")
		kept(t, p, "GitHub is unavailable")
	})
	t.Run("push URL differs", func(t *testing.T) {
		e, _ := squashed(t)
		e.Git(e.Dev, "remote", "set-url", "--push", "origin", e.Hub)
		_, p := plan(t, e, fake(), "feat/a")
		kept(t, p, "different URL")
	})
	t.Run("remote has unmerged commits", func(t *testing.T) {
		e, _ := squashed(t)
		e.Git(e.Hub, "fetch", "-q", "origin")
		e.Git(e.Hub, "checkout", "-q", "-B", "feat/a", "origin/feat/a")
		e.Replace(e.Hub, 14, "unmerged")
		e.Commit(e.Hub, "more")
		e.Git(e.Hub, "push", "-q", "origin", "feat/a")
		for _, fetched := range []bool{false, true} {
			if fetched {
				e.Git(e.Dev, "fetch", "-q", "origin")
			}
			_, p := plan(t, e, fake(), "feat/a")
			kept(t, p, "not proven merged")
		}
	})
	t.Run("local branch not deleted", func(t *testing.T) {
		e, _ := squashed(t)
		res, p := plan(t, e, fake(), "feat/a")
		e.Git(e.Dev, "checkout", "-q", "feat/a")
		rep := execute(t, e, res, p)
		if len(rep.FailedRemote) != 1 || onOrigin(e, "feat/a") == "" {
			t.Fatalf("%+v", rep)
		}
	})
}

func TestRemoteNameDiffersFromLocal(t *testing.T) {
	e, _ := squashed(t)
	e.Git(e.Dev, "branch", "-m", "feat/a", "local-name")
	res, p := plan(t, e, fake(), "local-name")
	if len(p.Remote) != 1 || p.Remote[0].Branch != "feat/a" {
		t.Fatalf("%+v", p)
	}
	if rep := execute(t, e, res, p); len(rep.DeletedRemote) != 1 || onOrigin(e, "feat/a") != "" {
		t.Fatalf("%+v", rep)
	}
}
