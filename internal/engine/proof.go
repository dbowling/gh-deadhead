package engine

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/dbowling/gh-deadhead/internal/gitx"
)

// subject is a commit (a local tip or a remote tip) we try to prove is in base.
type subject struct {
	sha         string
	ancestor    bool
	mb          string
	ahead       int
	behind      int
	cherryTotal int
	cherryDone  int
	patchID     string
	raw         []rawFile
}

type rawFile struct {
	File
	blob string // blob at the tip ("" when deleted)
}

func isZero(s string) bool { return strings.Trim(s, "0") == "" }

func parseRaw(b []byte) []rawFile {
	toks := strings.Split(string(b), "\x00")
	var out []rawFile
	for i := 0; i < len(toks); {
		t := toks[i]
		if !strings.HasPrefix(t, ":") {
			i++
			continue
		}
		f := strings.Fields(t)
		if len(f) < 5 || i+1 >= len(toks) {
			break
		}
		st := f[4][:1]
		rf := rawFile{File: File{Status: st}}
		if st == "R" || st == "C" {
			if i+2 >= len(toks) {
				break
			}
			rf.OldPath, rf.Path = toks[i+1], toks[i+2]
			rf.Status = "R"
			i += 3
		} else {
			rf.Path = toks[i+1]
			i += 2
		}
		if st == "T" {
			rf.Status = "M"
		}
		if !isZero(f[3]) {
			rf.blob = f[3]
		}
		out = append(out, rf)
	}
	return out
}

// prepare gathers the cheap, per-commit facts. It only reads.
func prepare(ctx context.Context, g gitx.Runner, baseRef, sha string, ancestor bool) *subject {
	s := &subject{sha: sha, ancestor: ancestor}
	if ancestor {
		return s
	}
	if mb, err := g.String(ctx, "merge-base", baseRef, sha); err == nil {
		s.mb = mb
	}
	if out, err := g.String(ctx, "rev-list", "--left-right", "--count", baseRef+"..."+sha); err == nil {
		if f := strings.Fields(out); len(f) == 2 {
			s.behind, _ = strconv.Atoi(f[0])
			s.ahead, _ = strconv.Atoi(f[1])
		}
	}
	if out, err := g.Run(ctx, "cherry", baseRef, sha); err == nil {
		for _, l := range strings.Split(string(out), "\n") {
			switch {
			case strings.HasPrefix(l, "- "):
				s.cherryTotal++
				s.cherryDone++
			case strings.HasPrefix(l, "+ "):
				s.cherryTotal++
			}
		}
	}
	if s.mb == "" {
		return s
	}
	if out, err := g.Run(ctx, "diff", "--raw", "--no-abbrev", "-M", "-z", "--no-ext-diff", "--no-textconv", s.mb, sha); err == nil {
		s.raw = parseRaw(out)
	}
	if d, err := g.Run(ctx, "diff", "--no-renames", "--no-ext-diff", "--no-textconv", s.mb, sha); err == nil && len(d) > 0 {
		if out, err := g.RunStdin(ctx, bytesReader(d), "patch-id", "--stable"); err == nil {
			s.patchID, _, _ = strings.Cut(strings.TrimSpace(string(out)), " ")
		}
	}
	return s
}

// shared holds the once-per-run passes over base.
type shared struct {
	g        gitx.Runner
	baseRef  string
	baseName string // e.g. origin/main, for messages
	baseTree string
	squash   map[string]string          // patch-id -> base commit
	hist     map[string]map[string]bool // path -> blobs seen in base history ("" = deleted)
	baseNow  map[string]string          // path -> blob now ("" = missing)
}

// buildShared runs the log passes limited to the oldest merge-base.
func buildShared(ctx context.Context, g gitx.Runner, baseRef string, subs []*subject) (*shared, error) {
	sh := &shared{g: g, baseRef: baseRef, baseName: strings.TrimPrefix(baseRef, "refs/remotes/"),
		squash: map[string]string{}, hist: map[string]map[string]bool{}, baseNow: map[string]string{}}
	tree, err := g.String(ctx, "rev-parse", baseRef+"^{tree}")
	if err != nil {
		return nil, err
	}
	sh.baseTree = tree

	mbSet := map[string]bool{}
	paths := map[string]bool{}
	for _, s := range subs {
		if s == nil || s.ancestor || s.mb == "" {
			continue
		}
		mbSet[s.mb] = true
		for _, f := range s.raw {
			paths[f.Path] = true
		}
	}
	if len(mbSet) == 0 {
		return sh, nil
	}
	oldest, err := oldestCommit(ctx, g, mbSet)
	if err != nil {
		return nil, err
	}

	// One pass: patch-id of every non-merge commit that landed on base since.
	out, err := g.Pipe(ctx,
		[]string{"log", "-p", "--no-merges", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color", baseRef, "^" + oldest},
		[]string{"patch-id", "--stable"})
	if err != nil {
		return nil, err
	}
	for _, l := range strings.Split(string(out), "\n") {
		if pid, commit, ok := strings.Cut(l, " "); ok {
			if _, dup := sh.squash[pid]; !dup {
				sh.squash[pid] = commit
			}
		}
	}

	if len(paths) == 0 {
		return sh, nil
	}
	// One pass: every blob each interesting path has had on base.
	raw, err := g.Run(ctx, "log", "--no-renames", "--raw", "--no-abbrev", "-z", "--format=", "--root", baseRef, "^"+oldest)
	if err != nil {
		return nil, err
	}
	toks := strings.Split(string(raw), "\x00")
	for i := 0; i+1 < len(toks); {
		if !strings.HasPrefix(toks[i], ":") {
			i++
			continue
		}
		f := strings.Fields(toks[i])
		path := toks[i+1]
		i += 2
		if len(f) < 5 || !paths[path] {
			continue
		}
		blob := f[3]
		if isZero(blob) {
			blob = ""
		}
		if sh.hist[path] == nil {
			sh.hist[path] = map[string]bool{}
		}
		sh.hist[path][blob] = true
	}

	// One batch: what each path is on base right now.
	var in strings.Builder
	var order []string
	for p := range paths {
		if strings.ContainsAny(p, "\n") {
			continue
		}
		order = append(order, p)
		in.WriteString(baseRef + ":" + p + "\n")
	}
	res, err := g.RunStdin(ctx, strings.NewReader(in.String()), "cat-file", "--batch-check")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(res), "\n")
	for i, p := range order {
		if i >= len(lines) {
			break
		}
		f := strings.Fields(lines[i])
		if len(f) == 3 && f[1] == "blob" {
			sh.baseNow[p] = f[0]
		}
	}
	return sh, nil
}

func oldestCommit(ctx context.Context, g gitx.Runner, set map[string]bool) (string, error) {
	args := []string{"log", "--no-walk=unsorted", "--format=%ct %H"}
	for c := range set {
		args = append(args, c)
	}
	out, err := g.String(ctx, args...)
	if err != nil {
		return "", err
	}
	best, bestT := "", int64(1<<62)
	for _, l := range strings.Split(out, "\n") {
		ts, h, ok := strings.Cut(l, " ")
		if !ok {
			continue
		}
		if t, _ := strconv.ParseInt(ts, 10, 64); t < bestT {
			best, bestT = h, t
		}
	}
	if best == "" {
		return "", fmt.Errorf("no merge-base commits resolved")
	}
	return best, nil
}

func (sh *shared) markers(s *subject) []File {
	files := make([]File, 0, len(s.raw))
	for _, rf := range s.raw {
		f := rf.File
		now := sh.baseNow[f.Path]
		switch {
		case now == rf.blob:
			f.Marker = "="
		case sh.hist[f.Path][rf.blob]:
			f.Marker = "~"
		default:
			f.Marker = "!"
		}
		files = append(files, f)
	}
	return files
}

// evaluate collects every proof that s is in base. Safe proofs short-circuit
// the expensive ones.
func (sh *shared) evaluate(ctx context.Context, s *subject) ([]Evidence, []File) {
	if s.ancestor {
		return []Evidence{{Kind: "ancestor", Level: LevelSafe,
			Detail: "tip is an ancestor of " + sh.baseName + " (merge commit or fast-forward)"}}, nil
	}
	files := sh.markers(s)
	var ev []Evidence
	if s.cherryTotal > 0 && s.cherryDone == s.cherryTotal {
		ev = append(ev, Evidence{Kind: "rebase-merge", Level: LevelSafe,
			Detail: fmt.Sprintf("all %d commits are in %s by patch-id (rebase merge or cherry-pick)", s.cherryTotal, sh.baseName)})
	}
	if c, ok := sh.squash[s.patchID]; ok && s.patchID != "" {
		ev = append(ev, Evidence{Kind: "squash-merge", Level: LevelSafe,
			Detail: fmt.Sprintf("branch diff matches base commit %s (squash merge)", short(c))})
	}
	if len(ev) == 0 && s.mb != "" {
		// Merging the tip into base would change nothing. This writes (unreachable)
		// objects, never refs, and is skipped when a cheaper proof exists.
		code, out, err := sh.g.Status(ctx, "merge-tree", "--write-tree", "--no-messages", sh.baseRef, s.sha)
		if err == nil && code == 0 && strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0]) == sh.baseTree {
			ev = append(ev, Evidence{Kind: "merge-tree", Level: LevelSafe,
				Detail: "merging the tip into " + sh.baseName + " changes nothing"})
		}
	}
	if len(ev) == 0 && len(files) > 0 {
		ok := true
		for _, f := range files {
			if f.Marker == "!" {
				ok = false
				break
			}
		}
		if ok {
			ev = append(ev, Evidence{Kind: "blobs-in-base", Level: LevelRisky,
				Detail: "every changed file's version exists in " + sh.baseName + " history, but no commit proof"})
		}
	}
	return ev, files
}

func maxLevel(ev []Evidence) Level {
	l := LevelNone
	for _, e := range ev {
		if e.Level > l {
			l = e.Level
		}
	}
	return l
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}
