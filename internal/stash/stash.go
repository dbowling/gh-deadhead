// Package stash reads the stash list without changing anything.
package stash

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/gitx"
)

// The parts of a stash.
const (
	Staged    = "staged"
	Unstaged  = "unstaged"
	Untracked = "untracked"
)

// File is one changed path in one part of a stash.
type File struct {
	Path   string `json:"path"`
	Status string `json:"status"` // git's letter: A, M, D, T
	Part   string `json:"part"`
}

// Stash is one entry of the stash list.
type Stash struct {
	Index     int       `json:"index"` // position when listed; it shifts on drop
	SHA       string    `json:"sha"`
	Time      time.Time `json:"date"`
	Subject   string    `json:"message"`
	Branch    string    `json:"branch,omitempty"` // empty when unknown
	Autostash bool      `json:"autostash"`
	FileCount int       `json:"file_count"`
	Untracked bool      `json:"has_untracked"`
	Files     []File    `json:"files"`

	// Set by Annotate.
	BranchDeleted  bool `json:"branch_deleted"`
	BranchPrunable bool `json:"branch_prunable"`
	OnBase         bool `json:"made_on_base"`
	InBase         bool `json:"tracked_changes_in_base"`

	parents []string
}

// ParseSubject reads the branch and autostash marker from a stash message.
func ParseSubject(s string) (branch string, autostash bool) {
	if s == "autostash" {
		return "", true
	}
	rest, ok := strings.CutPrefix(s, "WIP on ")
	if !ok {
		rest, ok = strings.CutPrefix(s, "On ")
	}
	if !ok {
		return "", false
	}
	name, msg, ok := strings.Cut(rest, ": ")
	if !ok || strings.ContainsAny(name, " :") { // also "(no branch)"
		return "", msg == "autostash"
	}
	return name, msg == "autostash"
}

// List returns the stashes, newest first, with their files.
func List(ctx context.Context, dir string) ([]Stash, error) {
	g := gitx.Runner{Dir: dir}
	code, _, err := g.Status(ctx, "rev-parse", "--verify", "--quiet", "refs/stash")
	if err != nil {
		return nil, err
	}
	if code != 0 {
		if _, err := g.Run(ctx, "rev-parse", "--git-dir"); err != nil {
			return nil, err
		}
		return []Stash{}, nil
	}
	out, err := g.Run(ctx, "log", "--walk-reflogs", "--no-show-signature", "-z", "--format=%H%x1f%ct%x1f%P%x1f%gs", "refs/stash", "--")
	if err != nil {
		return nil, err
	}
	var list []Stash
	for _, rec := range strings.Split(string(out), "\x00") {
		f := strings.SplitN(strings.TrimLeft(rec, "\n"), "\x1f", 4)
		if len(f) != 4 {
			continue
		}
		unix, _ := strconv.ParseInt(f[1], 10, 64)
		s := Stash{Index: len(list), SHA: f[0], Time: time.Unix(unix, 0), parents: strings.Fields(f[2]), Subject: f[3], Files: []File{}}
		s.Branch, s.Autostash = ParseSubject(s.Subject)
		list = append(list, s)
	}
	errs := make([]error, len(list))
	each(len(list), func(i int) { errs[i] = readFiles(ctx, g, &list[i]) })
	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("stash@{%d}: %w", i, err)
		}
	}
	return list, nil
}

func each(n int, fn func(int)) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i := range n {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			fn(i)
		}()
	}
	wg.Wait()
}

func readFiles(ctx context.Context, g gitx.Runner, s *Stash) error {
	// A stash commit has parents HEAD, index and optionally untracked files.
	if len(s.parents) < 2 {
		return nil // stored by hand; nothing to show
	}
	for _, part := range []struct{ name, from, to string }{
		{Staged, s.parents[0], s.parents[1]},
		{Unstaged, s.parents[1], s.SHA},
	} {
		out, err := g.Run(ctx, "diff", "--no-renames", "--no-ext-diff", "--name-status", "-z", part.from, part.to, "--")
		if err != nil {
			return err
		}
		f := strings.Split(string(out), "\x00")
		for i := 0; i+1 < len(f); i += 2 {
			s.Files = append(s.Files, File{Path: f[i+1], Status: f[i], Part: part.name})
		}
	}
	if len(s.parents) > 2 {
		// Often present but empty.
		out, err := g.Run(ctx, "ls-tree", "-r", "-z", "--full-tree", "--name-only", s.parents[2])
		if err != nil {
			return err
		}
		for _, p := range strings.Split(string(out), "\x00") {
			if p != "" {
				s.Files = append(s.Files, File{Path: p, Status: "A", Part: Untracked})
				s.Untracked = true
			}
		}
	}
	paths := map[string]bool{}
	for _, f := range s.Files {
		paths[f.Path] = true
	}
	s.FileCount = len(paths)
	return nil
}

// Diff is one file's patch within one part of the stash.
func Diff(ctx context.Context, dir string, s Stash, f File) (string, error) {
	g := gitx.Runner{Dir: dir}
	var from, to string
	switch {
	case f.Part == Staged && len(s.parents) > 1:
		from, to = s.parents[0], s.parents[1]
	case f.Part == Unstaged && len(s.parents) > 1:
		from, to = s.parents[1], s.SHA
	case f.Part == Untracked && len(s.parents) > 2:
		out, err := g.RunStdin(ctx, strings.NewReader(""), "hash-object", "-t", "tree", "--stdin")
		if err != nil {
			return "", err
		}
		from, to = strings.TrimSpace(string(out)), s.parents[2]
	default:
		return "", fmt.Errorf("no %s changes in this stash", f.Part)
	}
	out, err := g.Run(ctx, "--literal-pathspecs", "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", from, to, "--", f.Path)
	return string(out), err
}

// Annotate sets the flags that depend on the branch analysis.
func Annotate(ctx context.Context, dir string, list []Stash, res *engine.Result) ([]Stash, error) {
	g := gitx.Runner{Dir: dir}
	out := append([]Stash(nil), list...)
	branches := map[string]*engine.Branch{}
	for _, b := range res.Branches {
		branches[b.Name] = b
	}
	for i := range out {
		s := &out[i]
		if s.Branch == "" {
			continue
		}
		b := branches[s.Branch]
		s.OnBase = s.Branch == res.Base
		s.BranchDeleted = b == nil
		s.BranchPrunable = b != nil && b.Preselected
	}
	return out, markInBase(ctx, g, out, res.BaseRef)
}

// markInBase flags stashes whose every tracked change (staged and unstaged) is
// a version of the file that the base has had.
func markInBase(ctx context.Context, g gitx.Runner, list []Stash, baseRef string) error {
	want := make([][]rawChange, len(list))
	paths := map[string]bool{}
	for i, s := range list {
		if len(s.parents) < 2 {
			continue
		}
		for _, pair := range [][2]string{{s.parents[0], s.parents[1]}, {s.parents[1], s.SHA}} {
			out, err := g.Run(ctx, "diff", "--raw", "--no-abbrev", "--no-renames", "--no-ext-diff", "-z", pair[0], pair[1], "--")
			if err != nil {
				return err
			}
			for _, c := range parseRaw(out) {
				want[i] = append(want[i], c)
				paths[c.path] = true
			}
		}
	}
	all := make([]string, 0, len(paths))
	for p := range paths {
		all = append(all, p)
	}
	sort.Strings(all)
	seen := map[rawChange]bool{}
	for start := 0; start < len(all); start += 500 {
		args := []string{"--literal-pathspecs", "log", "--no-show-signature", "--format=", "--raw", "--no-abbrev",
			"--no-renames", "--diff-merges=first-parent", "-z", baseRef, "--"}
		out, err := g.Run(ctx, append(args, all[start:min(start+500, len(all))]...)...)
		if err != nil {
			return err
		}
		for _, c := range parseRaw(out) {
			seen[c] = true
		}
	}
	for i := range list {
		list[i].InBase = len(want[i]) > 0
		for _, c := range want[i] {
			list[i].InBase = list[i].InBase && seen[c]
		}
	}
	return nil
}

type rawChange struct{ path, blob string } // blob is all zeros for a deletion

func parseRaw(b []byte) []rawChange {
	var out []rawChange
	f := strings.Split(string(b), "\x00")
	for i := 0; i+1 < len(f); i++ {
		meta := strings.TrimLeft(f[i], "\n")
		if !strings.HasPrefix(meta, ":") {
			continue
		}
		if m := strings.Fields(meta); len(m) >= 5 {
			out = append(out, rawChange{f[i+1], m[3]})
			i++
		}
	}
	return out
}
