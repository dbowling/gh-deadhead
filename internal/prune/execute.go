package prune

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/gitx"
)

// Report says what Execute did.
type Report struct {
	Deleted []Entry
	Failed  []Skip

	DeletedRemote []Entry
	FailedRemote  []Skip
}

const stampFormat = "20060102T150405.000000Z"

// Execute deletes the planned branches. Every condition that made a branch
// deletable is checked again immediately before it is touched; anything that
// changed since the analysis is left alone and reported.
func Execute(ctx context.Context, dir string, res *engine.Result, plan Plan) (Report, error) {
	g := gitx.Runner{Dir: dir}
	var rep Report

	// The proofs were made against res.BaseSHA. Base may advance, not rewind.
	base, err := g.String(ctx, "rev-parse", "--verify", "refs/remotes/"+res.Remote+"/"+res.Base+"^{commit}")
	if err != nil {
		return rep, fmt.Errorf("cannot read base %s: %w", res.BaseRef, err)
	}
	if base != res.BaseSHA {
		if code, _, err := g.Status(ctx, "merge-base", "--is-ancestor", res.BaseSHA, base); err != nil || code != 0 {
			return rep, fmt.Errorf("%s was rewritten since the analysis; run again", res.BaseRef)
		}
	}
	log, err := logPath(ctx, g)
	if err != nil {
		return rep, err
	}
	top, err := g.String(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		top = "" // bare repository: there is no current worktree
	}
	stamp := time.Now().UTC()
	for _, it := range plan.Items {
		e, err := deleteOne(ctx, g, res, it, realPath(top), log, stamp)
		if err != nil {
			rep.Failed = append(rep.Failed, Skip{it.Name, err.Error()})
			continue
		}
		rep.Deleted = append(rep.Deleted, e)
	}
	executeRemote(ctx, g, res, plan, &rep, log, stamp)
	return rep, nil
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func deleteOne(ctx context.Context, g gitx.Runner, res *engine.Result, it Item, top, log string, stamp time.Time) (Entry, error) {
	var none Entry
	ref := "refs/heads/" + it.Name
	if it.Name == res.Base {
		return none, fmt.Errorf("base branch")
	}
	if it.Level == engine.LevelNone {
		return none, fmt.Errorf("not proven merged")
	}
	if now, err := g.String(ctx, "rev-parse", "--verify", "--quiet", ref); err != nil || now != it.SHA {
		return none, fmt.Errorf("the branch moved or disappeared since the analysis")
	}
	if head, err := g.String(ctx, "symbolic-ref", "--quiet", "HEAD"); err == nil && head == ref {
		return none, fmt.Errorf("current branch")
	}
	if res.TowerPins {
		if v, err := g.String(ctx, "config", "--type=bool", "branch."+it.Name+".gtpinned"); err == nil && v == "true" {
			return none, fmt.Errorf("pinned in Git Tower")
		}
	}
	remove, err := checkWorktree(ctx, g, it, top)
	if err != nil {
		return none, err
	}

	cfg, err := branchConfig(ctx, g, it.Name)
	if err != nil {
		return none, fmt.Errorf("reading branch settings: %w", err)
	}
	e := Entry{Kind: KindBranch, Time: stamp, Name: it.Name, SHA: it.SHA,
		Ref: TrashPrefix + stamp.Format(stampFormat) + "/" + it.Name, Config: cfg, PR: it.PR, Worktree: remove}
	// Keep the commits alive, then record it, then delete.
	if _, err := g.Run(ctx, "update-ref", e.Ref, it.SHA, ""); err != nil {
		return none, fmt.Errorf("saving undo ref: %w", err)
	}
	if err := appendLog(log, e); err != nil {
		return none, fmt.Errorf("writing undo log: %w", err)
	}
	abandon := func() {
		_ = rewriteLog(ctx, g.Dir, func(x Entry) bool { return x.Ref != e.Ref })
		_, _ = g.Run(ctx, "update-ref", "-d", e.Ref, it.SHA)
	}
	if remove != "" {
		// Never --force: git refuses if anything is modified or untracked.
		if _, err := g.Run(ctx, "worktree", "remove", remove); err != nil {
			abandon()
			return none, fmt.Errorf("removing worktree: %w", err)
		}
	}
	// -D because -d refuses squash merges; the checks above are our own.
	if _, err := g.Run(ctx, "branch", "-D", "--", it.Name); err != nil {
		if remove == "" {
			abandon()
			return none, err
		}
		return none, fmt.Errorf("worktree %s was removed but the branch was not: %w", remove, err)
	}
	return e, nil
}

// checkWorktree returns the worktree to remove for the branch, or "".
func checkWorktree(ctx context.Context, g gitx.Runner, it Item, top string) (string, error) {
	out, err := g.Run(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	blocks := strings.Split(strings.TrimSpace(string(out)), "\n\n")
	for i, block := range blocks {
		var path, branch string
		locked, prunable := false, false
		for _, l := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(l, "worktree "):
				path = realPath(strings.TrimPrefix(l, "worktree "))
			case strings.HasPrefix(l, "branch "):
				branch = strings.TrimPrefix(l, "branch refs/heads/")
			case l == "locked" || strings.HasPrefix(l, "locked "):
				locked = true
			case strings.HasPrefix(l, "prunable"):
				prunable = true
			}
		}
		if branch != it.Name {
			continue
		}
		switch {
		case i == 0:
			return "", fmt.Errorf("checked out in the main worktree")
		case path == top:
			return "", fmt.Errorf("checked out in the current worktree")
		case locked:
			return "", fmt.Errorf("worktree %s is locked", path)
		case path != it.Worktree:
			return "", fmt.Errorf("checked out in worktree %s, which was not part of the confirmation", path)
		case prunable:
			return "", fmt.Errorf("worktree %s is missing; run `git worktree prune` first", path)
		}
		status, err := gitx.Runner{Dir: path}.String(ctx, "status", "--porcelain=v1", "--untracked-files=normal")
		if err != nil {
			return "", fmt.Errorf("inspecting worktree %s: %w", path, err)
		}
		if status != "" {
			return "", fmt.Errorf("worktree %s has uncommitted or untracked changes", path)
		}
		return path, nil
	}
	return "", nil
}

// branchConfig captures branch.<name>.* so undo can restore it.
func branchConfig(ctx context.Context, g gitx.Runner, name string) ([]ConfigEntry, error) {
	pattern := `^branch\.` + regexp.QuoteMeta(name) + `\.[^.]+$`
	code, out, err := g.Status(ctx, "config", "--local", "-z", "--get-regexp", pattern)
	if err != nil {
		return nil, err
	}
	if code == 1 {
		return nil, nil // no settings
	}
	if code != 0 {
		return nil, fmt.Errorf("git config exited %d", code)
	}
	var cfg []ConfigEntry
	for _, rec := range strings.Split(string(out), "\x00") {
		if rec == "" {
			continue
		}
		k, v, _ := strings.Cut(rec, "\n")
		cfg = append(cfg, ConfigEntry{k, v})
	}
	return cfg, nil
}
