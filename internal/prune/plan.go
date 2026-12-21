// Package prune deletes merged branches and their clean worktrees, leaving a
// recoverable trail. It is the only package that mutates the repository.
package prune

import (
	"context"
	"sort"
	"strings"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/gitx"
)

// Item is one local branch to delete.
type Item struct {
	Name     string
	SHA      string
	Level    engine.Level
	Proof    string
	PR       int
	Worktree string // linked worktree to remove first
	// Ignored counts ignored files and directories in that worktree. Removing
	// the worktree deletes them.
	Ignored  int
	Warnings []string
}

// Skip is a requested branch that will not be touched.
type Skip struct{ Name, Reason string }

// Plan is exactly what Execute will attempt.
type Plan struct {
	Items   []Item
	Skipped []Skip
	// Remote deletions are opt-in; AddRemote fills these.
	Remotes       string // the git remote's name
	Remote        []RemoteItem
	RemoteSkipped []Skip
}

// Worktrees lists the worktrees the plan removes.
func (p Plan) Worktrees() []Item {
	var out []Item
	for _, it := range p.Items {
		if it.Worktree != "" {
			out = append(out, it)
		}
	}
	return out
}

// Build turns requested branch names into a plan. Branches that are blocked or
// not proven merged are skipped whatever the caller asked for.
func Build(ctx context.Context, dir string, res *engine.Result, names []string) Plan {
	byName := map[string]*engine.Branch{}
	for _, b := range res.Branches {
		byName[b.Name] = b
	}
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	var p Plan
	for _, n := range sorted {
		b := byName[n]
		switch {
		case b == nil:
			p.Skipped = append(p.Skipped, Skip{n, "no such branch"})
		case len(b.Blockers) > 0:
			p.Skipped = append(p.Skipped, Skip{n, strings.Join(b.Blockers, "; ")})
		case !b.Selectable || b.Group == engine.GroupNotInMain || b.Level == engine.LevelNone:
			p.Skipped = append(p.Skipped, Skip{n, "not proven merged"})
		default:
			it := Item{Name: b.Name, SHA: b.Tip, Level: b.Level, Warnings: b.Warnings}
			if len(b.Evidence) > 0 {
				it.Proof = b.Evidence[len(b.Evidence)-1].Detail
			}
			if b.PR != nil {
				it.PR = b.PR.Number
			}
			if wt := b.Worktree; wt != nil && wt.Removable {
				it.Worktree = wt.Path
				it.Ignored = ignoredCount(ctx, wt.Path)
			}
			p.Items = append(p.Items, it)
		}
	}
	return p
}

func ignoredCount(ctx context.Context, path string) int {
	out, err := gitx.Runner{Dir: path}.Run(ctx, "status", "--porcelain=v1", "--ignored")
	if err != nil {
		return 0
	}
	n := 0
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "!! ") {
			n++
		}
	}
	return n
}
