package engine

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/dbowling/gh-deadhead/internal/gitx"
	"github.com/dbowling/gh-deadhead/internal/version"
)

// work is the per-branch scratch state between passes.
type work struct {
	ref      refInfo
	b        *Branch
	local    *subject
	remote   *subject // the remote tip, when it is ahead of local and present locally
	reflog   []string
	wtDirty  int
	wtErr    error
	authors  []string
	remoteOK bool
}

// Analyze classifies every local branch. It never modifies the repository
// beyond fetching the base branch (unless NoFetch) and writing unreachable
// objects for `git merge-tree`.
func Analyze(ctx context.Context, o Options) (*Result, error) {
	g := gitx.Runner{Dir: o.Dir}
	if _, err := g.CheckVersion(ctx, version.MinGit); err != nil {
		return nil, err
	}
	if _, err := g.String(ctx, "rev-parse", "--git-dir"); err != nil {
		return nil, fmt.Errorf("not a git repository: %w", err)
	}
	if o.Workers == 0 {
		o.Workers = 8
	}
	if o.Threshold == LevelNone {
		o.Threshold = LevelSafe
	}
	remote, err := resolveRemote(ctx, g, o.Remote)
	if err != nil {
		return nil, err
	}
	base := resolveBase(ctx, g, remote, o.Base)
	res := &Result{Remote: remote, Base: base, Threshold: o.Threshold, Warnings: []string{}}

	if !o.NoFetch {
		if _, err := g.Run(ctx, "fetch", "--quiet", remote, base); err != nil {
			res.Warnings = append(res.Warnings, "could not fetch "+remote+" "+base+": "+err.Error())
		}
	}
	baseRef := "refs/remotes/" + remote + "/" + base
	res.BaseRef = remote + "/" + base
	baseSHA, err := g.String(ctx, "rev-parse", "--verify", "--quiet", baseRef+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("base %s not found locally; fetch it or pass --base", res.BaseRef)
	}
	res.BaseSHA = baseSHA

	refs, err := listBranches(ctx, g)
	if err != nil {
		return nil, err
	}
	mergedOut, err := g.String(ctx, "for-each-ref", "--merged="+baseRef, "--format=%(refname)", "refs/heads")
	if err != nil {
		return nil, err
	}
	merged := map[string]bool{}
	for _, l := range strings.Fields(mergedOut) {
		merged[strings.TrimPrefix(l, "refs/heads/")] = true
	}

	remoteHeads, err := lsRemoteHeads(ctx, g, remote)
	res.RemoteChecked = err == nil
	if err != nil {
		res.Warnings = append(res.Warnings, "could not list remote branches: "+err.Error())
	}
	wts, _ := listWorktrees(ctx, g)
	wtByPath := map[string]worktreeInfo{}
	for _, w := range wts {
		wtByPath[w.path] = w
	}
	stashes := stashCounts(ctx, g)
	email, _ := g.String(ctx, "config", "user.email")

	ws := make([]*work, len(refs))
	for i, r := range refs {
		b := &Branch{Name: r.name, Tip: r.sha, LastCommit: r.when, Subject: r.subject, Current: r.current,
			Evidence: []Evidence{}, Blockers: []string{}, Warnings: []string{}, Files: []File{}}
		// Upstream: ignore one that is the base itself (tracking origin/main).
		if r.remoteName == remote && r.remoteRef != "" && r.remoteRef != "refs/heads/"+base {
			b.RemoteBranch = strings.TrimPrefix(r.remoteRef, "refs/heads/")
			b.Upstream = remote + "/" + b.RemoteBranch
		} else {
			b.RemoteBranch = r.name
		}
		if res.RemoteChecked {
			sha, ok := remoteHeads[b.RemoteBranch]
			b.RemoteExists = &ok
			b.RemoteTip = sha
		}
		ws[i] = &work{ref: r, b: b}
	}

	// Pass 1 (parallel, per branch): cheap facts and per-commit proofs.
	parallel(o.Workers, len(ws), func(i int) {
		w := ws[i]
		r, b := w.ref, w.b
		w.local = prepare(ctx, g, baseRef, r.sha, merged[r.name])
		b.Ahead, b.Behind = w.local.ahead, w.local.behind
		if w.local.ancestor {
			if out, err := g.String(ctx, "reflog", "show", "--format=%gs", "refs/heads/"+r.name); err == nil && out != "" {
				w.reflog = strings.Split(out, "\n")
			}
		} else {
			if out, err := g.String(ctx, "log", "--format=%ae", baseRef+".."+r.sha); err == nil {
				seen := map[string]bool{}
				for _, a := range strings.Fields(out) {
					if email != "" && !seen[a] && !strings.EqualFold(a, email) {
						seen[a] = true
						w.authors = append(w.authors, a)
					}
				}
			}
			// A remote tip ahead of ours that we already have locally.
			if rt := b.RemoteTip; rt != "" && rt != r.sha && b.RemoteExists != nil && *b.RemoteExists {
				if code, _, _ := g.Status(ctx, "cat-file", "-e", rt+"^{commit}"); code == 0 {
					if code, _, _ := g.Status(ctx, "merge-base", "--is-ancestor", r.sha, rt); code == 0 {
						anc, _, _ := g.Status(ctx, "merge-base", "--is-ancestor", rt, baseRef)
						w.remote = prepare(ctx, g, baseRef, rt, anc == 0)
					}
				}
			}
		}
		if out, err := g.String(ctx, "rev-list", "--count", r.sha, "--not", "--remotes"); err == nil {
			_, _ = fmt.Sscanf(out, "%d", &b.Unpushed)
		}
		if r.wtPath != "" && !r.current {
			if wi, ok := wtByPath[realPath(r.wtPath)]; ok {
				b.Worktree = &Worktree{Path: wi.path, Main: wi.main, Locked: wi.locked}
				if !wi.prune {
					w.wtDirty, w.wtErr = dirtyCount(ctx, wi.path)
				}
			}
		}
	})

	// Pass 2 (global): the single log passes over base.
	var subs []*subject
	for _, w := range ws {
		subs = append(subs, w.local, w.remote)
	}
	sh, err := buildShared(ctx, g, baseRef, subs)
	if err != nil {
		return nil, err
	}

	// Pass 3 (parallel, per branch): decide.
	parallel(o.Workers, len(ws), func(i int) {
		w := ws[i]
		b := w.b
		ev, files := sh.evaluate(ctx, w.local)
		b.Files = nonNil(files)
		if w.local.ancestor {
			ev = []Evidence{ancestorEvidence(w.reflog, sh.baseName)}
		}
		lvl := maxLevel(ev)
		if lvl < LevelSafe && w.remote != nil {
			if rev, _ := sh.evaluate(ctx, w.remote); maxLevel(rev) == LevelSafe {
				ev = append(ev, Evidence{Kind: "behind-remote", Level: LevelBehindRemote,
					Detail: fmt.Sprintf("tip is behind %s/%s (%s), which is in %s: %s",
						res.Remote, b.RemoteBranch, short(w.remote.sha), sh.baseName, rev[0].Detail)})
			}
		}
		b.Evidence = append(b.Evidence[:0], ev...)
		b.Level = maxLevel(ev)
		switch {
		case b.Level == LevelSafe:
			b.Group = GroupClearly
		case b.Level > LevelNone:
			b.Group = GroupProbably
		default:
			b.Group = GroupNotInMain
			b.Reason = notInMainReason(b, sh.baseName)
		}
	})

	for _, w := range ws {
		finish(w, res, o, base, stashes, email)
		res.Branches = append(res.Branches, w.b)
	}
	sort.SliceStable(res.Branches, func(i, j int) bool {
		a, b := res.Branches[i], res.Branches[j]
		if ga, gb := groupRank(a.Group), groupRank(b.Group); ga != gb {
			return ga < gb
		}
		if a.Level != b.Level {
			return a.Level > b.Level
		}
		return a.Name < b.Name
	})
	return res, nil
}

func groupRank(g Group) int {
	switch g {
	case GroupClearly:
		return 0
	case GroupProbably:
		return 1
	}
	return 2
}

func nonNil(f []File) []File {
	if f == nil {
		return []File{}
	}
	return f
}

func ancestorEvidence(reflog []string, baseName string) Evidence {
	own := false
	for _, l := range reflog {
		if !strings.HasPrefix(l, "branch: Created from") {
			own = true
		}
	}
	if len(reflog) > 0 && !own {
		return Evidence{Kind: "no-own-commits", Level: LevelSafe, Detail: "no commits of its own"}
	}
	return Evidence{Kind: "ancestor", Level: LevelSafe,
		Detail: "tip is an ancestor of " + baseName + " (merge commit or fast-forward)"}
}

func notInMainReason(b *Branch, baseName string) string {
	exists := b.RemoteExists != nil && *b.RemoteExists
	switch {
	case exists && b.RemoteTip == b.Tip:
		return "pushed, not merged into " + baseName + " (PR state needs GitHub data)"
	case exists:
		return "pushed, but local and remote differ and neither is merged into " + baseName
	case b.Upstream != "" && b.RemoteExists != nil:
		return "upstream is gone and the work is not in " + baseName
	case b.Ahead > 0:
		return fmt.Sprintf("never pushed: %d commits not in %s", b.Ahead, baseName)
	}
	return "not merged into " + baseName
}

// finish adds blockers, warnings and selection state.
func finish(w *work, res *Result, o Options, base string, stashes map[string]int, email string) {
	b, r := w.b, w.ref
	if r.current {
		b.Blockers = append(b.Blockers, "current branch")
	}
	if r.name == base {
		b.Blockers = append(b.Blockers, "base branch")
	}
	if wt := b.Worktree; wt != nil {
		switch {
		case wt.Main:
			b.Blockers = append(b.Blockers, "checked out in the main worktree at "+wt.Path)
		case wt.Locked:
			b.Blockers = append(b.Blockers, "checked out in locked worktree "+wt.Path)
		case w.wtErr == nil && w.wtDirty > 0:
			wt.Dirty = w.wtDirty
			b.Blockers = append(b.Blockers, fmt.Sprintf("checked out in worktree %s with %d uncommitted or untracked changes", wt.Path, w.wtDirty))
		case w.wtErr != nil:
			b.Blockers = append(b.Blockers, "checked out in worktree "+wt.Path+" that could not be inspected")
		default:
			wt.Removable = true
		}
	}
	if n := stashes[r.name]; n > 0 {
		b.Warnings = append(b.Warnings, fmt.Sprintf("%d stash(es) made on this branch", n))
	}
	if b.Unpushed > 0 && b.Group != GroupNotInMain {
		b.Warnings = append(b.Warnings, fmt.Sprintf("%d commit(s) no remote ref has; after deletion they live only in the undo ref", b.Unpushed))
	}
	if len(w.authors) > 0 {
		b.Warnings = append(b.Warnings, fmt.Sprintf("commits by other authors: %s", strings.Join(w.authors, ", ")))
	}
	b.Selectable = b.Group != GroupNotInMain && len(b.Blockers) == 0
	b.Preselected = b.Selectable && b.Level >= o.Threshold
}
