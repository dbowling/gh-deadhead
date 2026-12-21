package prune

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dbowling/gh-deadhead/internal/gitx"
)

// DefaultRetentionDays is how long undo refs are kept by `undo --purge`.
const DefaultRetentionDays = 90

// Find picks an entry by its list number (1 is newest) or by branch name,
// taking the newest entry of the wanted kind. entries are oldest first.
func Find(entries []Entry, key string, remote bool) (Entry, error) {
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Name == key && (entries[i].Kind == KindRemote) == remote {
			return entries[i], nil
		}
	}
	if n, err := strconv.Atoi(key); err == nil && n >= 1 && n <= len(entries) {
		return entries[len(entries)-n], nil
	}
	return Entry{}, fmt.Errorf("no undo entry matches %q", key)
}

// Restore recreates the branch and its settings. It refuses to overwrite an
// existing branch. Removed worktrees are not recreated.
func Restore(ctx context.Context, dir string, e Entry) error {
	g := gitx.Runner{Dir: dir}
	if e.Kind == KindRemote {
		return restoreRemote(ctx, g, e)
	}
	if e.Kind == KindStash {
		return restoreStash(ctx, g, e)
	}
	if code, _, err := g.Status(ctx, "show-ref", "--verify", "--quiet", "refs/heads/"+e.Name); err != nil {
		return err
	} else if code == 0 {
		return fmt.Errorf("a branch named %q already exists", e.Name)
	}
	if code, _, _ := g.Status(ctx, "cat-file", "-e", e.SHA+"^{commit}"); code != 0 {
		return fmt.Errorf("commit %s is gone (purged and garbage collected)", e.SHA)
	}
	if _, err := g.Run(ctx, "branch", "--no-track", "--", e.Name, e.SHA); err != nil {
		return err
	}
	prefix := "branch." + e.Name + "."
	seen := map[string]bool{}
	for _, c := range e.Config {
		if !strings.HasPrefix(c.Key, prefix) {
			continue // never let a log line set unrelated config
		}
		op := "--replace-all"
		if seen[c.Key] {
			op = "--add"
		}
		seen[c.Key] = true
		if _, err := g.Run(ctx, "config", "--local", op, c.Key, c.Value); err != nil {
			return fmt.Errorf("branch restored, but setting %s failed: %w", c.Key, err)
		}
	}
	return nil
}

// Purge deletes undo refs and log entries older than days. After git garbage
// collects, those branches cannot be restored. It returns how many refs went.
func Purge(ctx context.Context, dir string, days int, now time.Time) (int, error) {
	g := gitx.Runner{Dir: dir}
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
	out, err := g.String(ctx, "for-each-ref", "--format=%(refname) %(objectname)", strings.TrimSuffix(TrashPrefix, "/"))
	if err != nil {
		return 0, err
	}
	gone := map[string]bool{}
	for _, l := range strings.Split(out, "\n") {
		ref, sha, ok := strings.Cut(l, " ")
		if !ok {
			continue
		}
		stamp, _, _ := strings.Cut(strings.TrimPrefix(ref, TrashPrefix), "/")
		at, err := time.Parse(stampFormat, strings.TrimSuffix(strings.TrimSuffix(stamp, remoteSuffix), stashSuffix))
		if err != nil || !at.Before(cutoff) {
			continue
		}
		if _, err := g.Run(ctx, "update-ref", "-d", ref, sha); err != nil {
			return len(gone), err
		}
		gone[ref] = true
	}
	return len(gone), rewriteLog(ctx, dir, func(e Entry) bool { return !gone[e.Ref] && !e.Time.Before(cutoff) })
}
