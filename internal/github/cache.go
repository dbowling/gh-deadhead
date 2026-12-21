package github

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Cached wraps a Client with an on-disk, per-name TTL cache.
type Cached struct {
	Inner Client
	// Dir is <git-common-dir>/gh-deadhead. Empty disables caching.
	Dir string
	// Key distinguishes repositories (host/owner/name).
	Key     string
	TTL     time.Duration
	Refresh bool // ignore stored entries, still store fresh ones
	Now     func() time.Time
}

type cacheFile struct {
	Entries map[string]cacheEntry `json:"entries"`
}

type cacheEntry struct {
	FetchedAt time.Time `json:"fetched_at"`
	Result    Result    `json:"result"`
}

func (c *Cached) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Cached) path() string {
	return filepath.Join(c.Dir, "prs-"+sanitize(c.Key)+".json")
}

func sanitize(s string) string {
	b := []byte(s)
	for i, ch := range b {
		safe := ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '.'
		if !safe {
			b[i] = '_'
		}
	}
	return string(b)
}

func (c *Cached) load() cacheFile {
	cf := cacheFile{Entries: map[string]cacheEntry{}}
	if c.Dir == "" {
		return cf
	}
	if b, err := os.ReadFile(c.path()); err == nil {
		_ = json.Unmarshal(b, &cf)
		if cf.Entries == nil {
			cf.Entries = map[string]cacheEntry{}
		}
	}
	return cf
}

func (c *Cached) save(cf cacheFile) {
	if c.Dir == "" {
		return
	}
	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		return
	}
	b, err := json.Marshal(cf)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(c.Dir, "prs-*.tmp")
	if err != nil {
		return
	}
	_, werr := tmp.Write(b)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), c.path()) != nil {
		_ = os.Remove(tmp.Name())
	}
}

// RepoInfo is not cached: it is one tiny query and the base must be current.
func (c *Cached) RepoInfo(ctx context.Context) (RepoInfo, error) { return c.Inner.RepoInfo(ctx) }

// CheckDeletion is never cached: it guards a destructive action.
func (c *Cached) CheckDeletion(ctx context.Context, names []string) (map[string][]string, error) {
	return c.Inner.CheckDeletion(ctx, names)
}

// PullRequests serves fresh entries from disk and fetches only the rest.
func (c *Cached) PullRequests(ctx context.Context, names []string) (map[string]Result, error) {
	cf := c.load()
	out := map[string]Result{}
	var miss []string
	for _, n := range dedupe(names) {
		if e, ok := cf.Entries[n]; ok && !c.Refresh && c.now().Sub(e.FetchedAt) < c.TTL {
			out[n] = e.Result
			continue
		}
		miss = append(miss, n)
	}
	if len(miss) == 0 {
		return out, nil
	}
	got, err := c.Inner.PullRequests(ctx, miss)
	if err != nil {
		return nil, err
	}
	for n, r := range got {
		out[n] = r
		cf.Entries[n] = cacheEntry{FetchedAt: c.now(), Result: r}
	}
	for n, e := range cf.Entries { // drop long-dead entries
		if c.now().Sub(e.FetchedAt) > 24*time.Hour*30 {
			delete(cf.Entries, n)
		}
	}
	c.save(cf)
	return out, nil
}
