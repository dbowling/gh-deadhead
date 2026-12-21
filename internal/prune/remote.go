package prune

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/gitx"
)

// RemoteItem is one remote branch to delete.
type RemoteItem struct {
	Local    string // the local branch it belongs to
	Branch   string
	SHA      string // the tip the lease expects
	Level    engine.Level
	Warnings []string
}

// pushTargetMatches fails when pushes would go to a different place than the
// repository the safety checks look at.
func pushTargetMatches(ctx context.Context, g gitx.Runner, remote string) error {
	fetch, err := g.String(ctx, "remote", "get-url", "--all", remote)
	if err != nil {
		return err
	}
	push, err := g.String(ctx, "remote", "get-url", "--push", "--all", remote)
	if err != nil {
		return err
	}
	first, _, _ := strings.Cut(fetch, "\n")
	if push != first {
		return fmt.Errorf("%s pushes to a different URL than it fetches from", remote)
	}
	return nil
}

// AddRemote plans remote deletions for the branches already in the plan. A
// remote branch qualifies only if its own tip meets the threshold, no open PR
// uses it as head or base, and GitHub protection allows deleting it.
func AddRemote(ctx context.Context, dir string, res *engine.Result, p Plan, threshold engine.Level) Plan {
	g := gitx.Runner{Dir: dir}
	byName := map[string]*engine.Branch{}
	for _, b := range res.Branches {
		byName[b.Name] = b
	}
	p.Remote, p.RemoteSkipped, p.Remotes = nil, nil, res.Remote
	skip := func(branch, why string) { p.RemoteSkipped = append(p.RemoteSkipped, Skip{branch, why}) }
	var cand []RemoteItem
	seen := map[string]bool{}
	for _, it := range p.Items {
		b := byName[it.Name]
		if b == nil || b.RemoteExists == nil || !*b.RemoteExists || seen[b.RemoteBranch] {
			continue
		}
		name := b.RemoteBranch
		seen[name] = true
		switch {
		case name == res.Base:
			skip(name, "base branch")
		case b.RemoteLevel < threshold:
			why := fmt.Sprintf("its tip is not proven merged at the %s threshold (remote level: %s)", threshold, b.RemoteLevel)
			if b.RemoteLevel == engine.LevelNone && b.RemoteTip != b.Tip {
				why += "; `git fetch` and run again if you lack its commits"
			}
			skip(name, why)
		default:
			r := RemoteItem{Local: it.Name, Branch: name, SHA: b.RemoteTip, Level: b.RemoteLevel}
			for _, other := range res.Branches {
				if other.Name != it.Name && other.RemoteBranch == name && other.Upstream != "" {
					r.Warnings = append(r.Warnings, "local branch "+other.Name+" also tracks it")
				}
			}
			cand = append(cand, r)
		}
	}
	if len(cand) == 0 {
		return p
	}
	blocked, err := checkGitHub(ctx, g, res, cand)
	for _, r := range cand {
		switch {
		case err != nil:
			skip(r.Branch, err.Error())
		case len(blocked[r.Branch]) > 0:
			skip(r.Branch, strings.Join(blocked[r.Branch], "; "))
		default:
			p.Remote = append(p.Remote, r)
		}
	}
	return p
}

func checkGitHub(ctx context.Context, g gitx.Runner, res *engine.Result, items []RemoteItem) (map[string][]string, error) {
	if res.GitHub == nil {
		return nil, fmt.Errorf("GitHub is unavailable, so open PRs and branch protection cannot be checked")
	}
	if err := pushTargetMatches(ctx, g, res.Remote); err != nil {
		return nil, err
	}
	names := make([]string, len(items))
	for i, r := range items {
		names[i] = r.Branch
	}
	return res.GitHub.CheckDeletion(ctx, names)
}

// executeRemote deletes the planned remote branches whose local branch was
// deleted, after checking GitHub again.
func executeRemote(ctx context.Context, g gitx.Runner, res *engine.Result, plan Plan, rep *Report, log string, stamp time.Time) {
	deleted := map[string]bool{}
	for _, e := range rep.Deleted {
		deleted[e.Name] = true
	}
	var items []RemoteItem
	for _, r := range plan.Remote {
		if deleted[r.Local] {
			items = append(items, r)
		} else {
			rep.FailedRemote = append(rep.FailedRemote, Skip{r.Branch, "its local branch was not deleted"})
		}
	}
	if len(items) == 0 {
		return
	}
	blocked, err := checkGitHub(ctx, g, res, items)
	for _, r := range items {
		switch {
		case err != nil:
			rep.FailedRemote = append(rep.FailedRemote, Skip{r.Branch, err.Error()})
		case len(blocked[r.Branch]) > 0:
			rep.FailedRemote = append(rep.FailedRemote, Skip{r.Branch, strings.Join(blocked[r.Branch], "; ")})
		default:
			e, err := deleteRemote(ctx, g, res.Remote, r, log, stamp)
			if err != nil {
				rep.FailedRemote = append(rep.FailedRemote, Skip{r.Branch, err.Error()})
				continue
			}
			rep.DeletedRemote = append(rep.DeletedRemote, e)
		}
	}
}

func deleteRemote(ctx context.Context, g gitx.Runner, remote string, r RemoteItem, log string, stamp time.Time) (Entry, error) {
	var none Entry
	if code, _, err := g.Status(ctx, "cat-file", "-e", r.SHA+"^{commit}"); err != nil || code != 0 {
		return none, fmt.Errorf("its commits are not available locally, so it could not be restored")
	}
	e := Entry{Kind: KindRemote, Time: stamp, Name: r.Branch, SHA: r.SHA, Remote: remote,
		Ref: TrashPrefix + stamp.Format(stampFormat) + remoteSuffix + "/" + remote + "/" + r.Branch}
	if _, err := g.Run(ctx, "update-ref", e.Ref, r.SHA, ""); err != nil {
		return none, fmt.Errorf("saving undo ref: %w", err)
	}
	if err := appendLog(log, e); err != nil {
		return none, fmt.Errorf("writing undo log: %w", err)
	}
	ref := "refs/heads/" + r.Branch
	// The lease makes the server refuse if someone pushed since we looked.
	_, err := g.Run(ctx, "push", "--porcelain", "--force-with-lease="+ref+":"+r.SHA, remote, ":"+ref)
	if err == nil {
		return e, nil
	}
	// The push may have landed even though it reported failure.
	out, lsErr := g.String(ctx, "ls-remote", remote, ref)
	switch {
	case lsErr != nil:
		return none, fmt.Errorf("push failed and the remote cannot be checked (undo entry kept): %w", err)
	case out == "":
		return e, nil
	}
	_ = rewriteLog(ctx, g.Dir, func(x Entry) bool { return x.Ref != e.Ref })
	_, _ = g.Run(ctx, "update-ref", "-d", e.Ref, r.SHA)
	return none, fmt.Errorf("push refused (did the branch move?): %w", err)
}

// restoreRemote pushes a deleted remote branch back, only if nothing has taken
// its name since.
func restoreRemote(ctx context.Context, g gitx.Runner, e Entry) error {
	ref := "refs/heads/" + e.Name
	if _, err := g.Run(ctx, "push", "--porcelain", "--force-with-lease="+ref+":", e.Remote, e.SHA+":"+ref); err != nil {
		return fmt.Errorf("could not recreate %s on %s (does it already exist?): %w", e.Name, e.Remote, err)
	}
	return nil
}
