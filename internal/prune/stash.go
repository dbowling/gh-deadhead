package prune

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dbowling/gh-deadhead/internal/gitx"
)

// StashReport says what a stash drop did.
type StashReport struct {
	Dropped []Entry
	Failed  []Skip
}

// stashList returns the stash commits; position is the current index.
func stashList(ctx context.Context, g gitx.Runner) (shas, messages []string, err error) {
	code, _, err := g.Status(ctx, "rev-parse", "--verify", "--quiet", "refs/stash")
	if err != nil || code != 0 {
		return nil, nil, err
	}
	out, err := g.Run(ctx, "log", "--walk-reflogs", "--no-show-signature", "-z", "--format=%H%x1f%gs", "refs/stash", "--")
	if err != nil {
		return nil, nil, err
	}
	for _, rec := range strings.Split(string(out), "\x00") {
		if sha, msg, ok := strings.Cut(strings.TrimLeft(rec, "\n"), "\x1f"); ok {
			shas, messages = append(shas, sha), append(messages, msg)
		}
	}
	return shas, messages, nil
}

// DropStashes drops the stashes with these commit IDs. Indexes are looked up
// now, not when they were listed, and the highest is dropped first so the
// others do not move. Each commit is saved for undo before it goes.
func DropStashes(ctx context.Context, dir string, shas []string) (StashReport, error) {
	var rep StashReport
	g := gitx.Runner{Dir: dir}
	log, err := logPath(ctx, g)
	if err != nil {
		return rep, err
	}
	current, messages, err := stashList(ctx, g)
	if err != nil {
		return rep, err
	}
	type target struct {
		index int
		sha   string
	}
	var targets []target
	used := map[int]bool{}
	for _, sha := range shas {
		found := false
		for i := len(current) - 1; i >= 0; i-- {
			if current[i] == sha && !used[i] {
				used[i], found = true, true
				targets = append(targets, target{i, sha})
				break
			}
		}
		if !found {
			rep.Failed = append(rep.Failed, Skip{short(sha), "no longer in the stash list"})
		}
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].index > targets[j].index })
	stamp := time.Now().UTC()
	for _, t := range targets {
		e := Entry{Kind: KindStash, Time: stamp, Name: "stash:" + short(t.sha), SHA: t.sha, Message: messages[t.index],
			Ref: TrashPrefix + stamp.Format(stampFormat) + stashSuffix + "/" + t.sha}
		if err := dropOne(ctx, g, log, t.index, e); err != nil {
			rep.Failed = append(rep.Failed, Skip{e.Name, err.Error()})
			continue
		}
		rep.Dropped = append(rep.Dropped, e)
	}
	return rep, nil
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func dropOne(ctx context.Context, g gitx.Runner, log string, index int, e Entry) error {
	at := fmt.Sprintf("stash@{%d}", index)
	if got, err := g.String(ctx, "rev-parse", "--verify", at); err != nil || got != e.SHA {
		return fmt.Errorf("the stash list changed; try again")
	}
	// The same commit may be dropped twice (stored twice); one ref covers both.
	if have, err := g.String(ctx, "rev-parse", "--verify", "--quiet", e.Ref); err != nil || have != e.SHA {
		if _, err := g.Run(ctx, "update-ref", e.Ref, e.SHA, ""); err != nil {
			return fmt.Errorf("saving undo ref: %w", err)
		}
	}
	if err := appendLog(log, e); err != nil {
		return fmt.Errorf("writing undo log: %w", err)
	}
	if _, err := g.Run(ctx, "stash", "drop", "--quiet", at); err != nil {
		// Keep the undo ref: a spare entry is harmless, a lost stash is not.
		return err
	}
	return nil
}

func restoreStash(ctx context.Context, g gitx.Runner, e Entry) error {
	shas, _, err := stashList(ctx, g)
	if err != nil {
		return err
	}
	for _, sha := range shas {
		if sha == e.SHA {
			return fmt.Errorf("that stash is already in the stash list")
		}
	}
	if code, _, _ := g.Status(ctx, "cat-file", "-e", e.SHA+"^{commit}"); code != 0 {
		return fmt.Errorf("commit %s is gone (purged and garbage collected)", e.SHA)
	}
	_, err = g.Run(ctx, "stash", "store", "-m", e.Message, e.SHA)
	return err
}
