package engine

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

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
	gitLevel Level
	// remoteAhead means the remote tip contains the local tip.
	remoteAhead    bool
	remoteGitLevel Level
	remoteVerdict  prVerdict
	verdict        prVerdict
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
	res := &Result{Remote: remote, Threshold: o.Threshold, Warnings: []string{}}
	src, defaultBranch := connectGitHub(ctx, g, o, remote, res)
	want := o.Base
	if want == "" {
		want = defaultBranch
	}
	base := resolveBase(ctx, g, remote, want)
	// The base can come from a config file in a cloned repository and is passed
	// to git, so it must be a plain branch name, never an option or refspec.
	if code, _, err := g.Status(ctx, "check-ref-format", "refs/heads/"+base); err != nil || code != 0 || strings.HasPrefix(base, "-") {
		return nil, fmt.Errorf("invalid base branch name %q", base)
	}
	res.Base = base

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
	pins := towerPins(ctx, g)
	res.TowerPins = !o.IgnoreTowerPins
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
		b.PRs = []PRRef{}
		ws[i] = &work{ref: r, b: b}
	}

	if o.OnList != nil {
		quick := make([]Branch, len(ws))
		for i, w := range ws {
			quick[i] = Branch{Name: w.b.Name, Tip: w.b.Tip, LastCommit: w.b.LastCommit, Current: w.b.Current}
		}
		o.OnList(quick)
	}

	// PR lookups run alongside pass 1.
	var prErr error
	prDone := make(chan struct{})
	go func() {
		defer close(prDone)
		if src == nil {
			return
		}
		var names []string
		for _, w := range ws {
			if w.b.Name != base {
				names = append(names, w.b.Name, w.b.RemoteBranch)
			}
		}
		prErr = src.load(ctx, names)
	}()

	// Pass 1 (parallel, per branch): cheap facts and per-commit proofs.
	parallel(o.Workers, len(ws), func(i int) {
		w := ws[i]
		r, b := w.ref, w.b
		w.local = prepare(ctx, g, baseRef, r.sha, merged[r.name])
		b.Ahead, b.Behind = w.local.ahead, w.local.behind
		b.MergeBase = w.local.mb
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
		}
		// A remote tip that differs from ours and that we already have.
		if rt := b.RemoteTip; rt != "" && rt != r.sha && b.RemoteExists != nil && *b.RemoteExists {
			if code, _, _ := g.Status(ctx, "cat-file", "-e", rt+"^{commit}"); code == 0 {
				w.remote = prepare(ctx, g, baseRef, rt, isAncestor(ctx, g, rt, baseRef))
				w.remoteAhead = isAncestor(ctx, g, r.sha, rt)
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

	<-prDone
	if prErr != nil {
		res.Warnings = append(res.Warnings, "could not load pull requests, using git evidence only: "+prErr.Error())
		src = nil
	}
	res.PRData = src != nil

	// Pass 2 (global): the single log passes over base.
	var subs []*subject
	for _, w := range ws {
		subs = append(subs, w.local, w.remote)
	}
	sh, err := buildShared(ctx, g, baseRef, subs)
	if err != nil {
		return nil, err
	}

	// Pass 3 (parallel, per branch): git proofs and the chosen PR.
	parallel(o.Workers, len(ws), func(i int) {
		w := ws[i]
		b := w.b
		ev, files := sh.evaluate(ctx, w.local)
		b.Files = nonNil(files)
		if w.local.ancestor {
			ev = []Evidence{ancestorEvidence(w.reflog, sh.baseName)}
		}
		if w.remote != nil {
			rev, _ := sh.evaluate(ctx, w.remote)
			w.remoteGitLevel = maxLevel(rev)
			if maxLevel(ev) < LevelSafe && w.remoteAhead && w.remoteGitLevel == LevelSafe {
				ev = append(ev, Evidence{Kind: "behind-remote", Level: LevelBehindRemote,
					Detail: fmt.Sprintf("tip is behind %s/%s (%s), which is in %s: %s",
						res.Remote, b.RemoteBranch, short(w.remote.sha), sh.baseName, rev[0].Detail)})
			}
		}
		b.Evidence = append(b.Evidence[:0], ev...)
		w.gitLevel = maxLevel(ev)
		if src != nil && b.Name != base {
			prs, more := src.forNames(b.Name, b.RemoteBranch)
			w.verdict = judgePR(ctx, g, prs, b.Tip, base)
			if w.remote != nil {
				w.remoteVerdict = judgePR(ctx, g, prs, w.remote.sha, base)
			}
			b.PRs = prRefs(prs, w.verdict.pr, w.verdict.match)
			for k := range b.PRs {
				if b.PRs[k].Selected {
					b.PR = &b.PRs[k]
				}
			}
			if len(prs) > 1 {
				b.Warnings = append(b.Warnings, fmt.Sprintf("%d PRs share this branch name (using #%d)", len(prs), w.verdict.pr.Number))
			}
			if more {
				b.Warnings = append(b.Warnings, "more PRs share this name than were checked (newest 10)")
			}
		}
	})

	// Pass 4 (serial): stacked parents, then the final group.
	stack := &stackResolver{g: g, src: src, baseRef: baseRef, base: base, local: map[string]localProof{}}
	for _, w := range ws {
		stack.local[w.b.Name] = localProof{tip: w.b.Tip, level: w.gitLevel}
	}
	for _, w := range ws {
		if err := decide(ctx, w, stack, sh.baseName); err != nil {
			res.Warnings = append(res.Warnings, "could not follow stacked PR for "+w.b.Name+": "+err.Error())
		}
		if err := decideRemote(ctx, w, stack); err != nil {
			res.Warnings = append(res.Warnings, "could not follow stacked PR for "+w.b.Name+": "+err.Error())
		}
	}

	if src != nil {
		res.GitHub = src.client
	}
	for _, w := range ws {
		w.b.Pinned = pins[w.b.Name]
		finish(w, res, o, base, stashes, email)
		w.b.Stale = o.Stale > 0 && w.b.Group == GroupNotInMain && w.b.Name != base && time.Since(w.b.LastCommit) > o.Stale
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

func notInMainReason(b *Branch, baseName string, havePR bool) string {
	exists := b.RemoteExists != nil && *b.RemoteExists
	switch {
	case exists && b.RemoteTip == b.Tip:
		if havePR {
			return "pushed, no PR"
		}
		return "pushed, not merged into " + baseName + " (no PR data)"
	case exists:
		return "pushed, but local and remote differ and neither is merged into " + baseName
	case b.Upstream != "" && b.RemoteExists != nil:
		if havePR {
			return "upstream is gone, no PR found, and the work is not in " + baseName
		}
		return "upstream is gone and the work is not in " + baseName
	case b.Ahead > 0:
		return fmt.Sprintf("never pushed: %d commits not in %s", b.Ahead, baseName)
	}
	return "not merged into " + baseName
}

// decide combines git and PR evidence into the branch's level and group.
func decide(ctx context.Context, w *work, stack *stackResolver, baseName string) error {
	b, v := w.b, w.verdict
	lvl, prLevel, stackNote, err := combine(ctx, w.gitLevel, v, stack, baseName)
	if v.evidence != nil && prLevel > LevelNone {
		e := *v.evidence
		e.Level = prLevel
		if v.stacked {
			e.Detail += " (stacked on " + v.pr.BaseRef + ")"
		}
		b.Evidence = append(b.Evidence, e)
	}
	if v.vetoRisky && lvl < LevelSafe {
		b.Evidence = []Evidence{}
	}
	if lvl == LevelSafe && v.pr != nil && v.pr.State == "OPEN" {
		b.Warnings = append(b.Warnings, fmt.Sprintf("open PR #%d uses this branch", v.pr.Number))
	}
	b.Level = lvl
	switch {
	case lvl == LevelSafe:
		b.Group = GroupClearly
	case lvl > LevelNone:
		b.Group = GroupProbably
	default:
		b.Group = GroupNotInMain
		switch {
		case stackNote != "":
			b.Reason = stackNote
		case v.reason != "":
			b.Reason = v.reason
		default:
			b.Reason = notInMainReason(b, baseName, stack.src != nil)
		}
	}
	// Strongest evidence last: it is the one shown in lists.
	sort.SliceStable(b.Evidence, func(i, j int) bool { return b.Evidence[i].Level < b.Evidence[j].Level })
	return err
}

// combine merges a git proof level with a PR verdict. stackNote explains a
// stacked PR whose parent is not in base.
func combine(ctx context.Context, gitLevel Level, v prVerdict, stack *stackResolver, baseName string) (lvl, prLevel Level, stackNote string, err error) {
	prLevel = v.level
	if v.stacked && gitLevel < prLevel {
		var parent Level
		parent, err = stack.reached(ctx, v.pr.MergeCommit, v.pr.BaseRef, 1)
		if parent < prLevel {
			prLevel = parent
		}
		if parent == LevelNone {
			stackNote = fmt.Sprintf("PR #%d merged into %s, which is not in %s yet", v.pr.Number, v.pr.BaseRef, baseName)
		}
	}
	lvl = max(gitLevel, prLevel)
	if v.vetoRisky && lvl < LevelSafe {
		lvl = LevelNone
	}
	return lvl, prLevel, stackNote, err
}

// decideRemote rates the remote branch's own tip, which is what a remote
// deletion would discard.
func decideRemote(ctx context.Context, w *work, stack *stackResolver) error {
	b := w.b
	switch {
	case b.RemoteExists == nil || !*b.RemoteExists:
		return nil
	case b.RemoteTip == b.Tip:
		b.RemoteLevel = b.Level
		return nil
	case w.remote == nil:
		return nil // not available locally, so it cannot be judged
	}
	var err error
	b.RemoteLevel, _, _, err = combine(ctx, w.remoteGitLevel, w.remoteVerdict, stack, "")
	return err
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
	for _, p := range o.Protect {
		if p.Match(r.name) || (b.RemoteBranch != r.name && p.Match(b.RemoteBranch)) {
			b.Protected = p.Reason
			break
		}
	}
	if b.Pinned && !o.IgnoreTowerPins && b.Protected == "" {
		b.Protected = "pinned in Git Tower"
	}
	if b.Protected != "" {
		b.Blockers = append(b.Blockers, "protected: "+b.Protected)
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
