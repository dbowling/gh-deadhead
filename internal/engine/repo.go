package engine

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dbowling/gh-deadhead/internal/github"
	"github.com/dbowling/gh-deadhead/internal/gitx"
)

type refInfo struct {
	name       string
	sha        string
	remoteName string // upstream:remotename
	remoteRef  string // upstream:remoteref (refs/heads/x)
	when       time.Time
	current    bool
	wtPath     string
	subject    string
}

func listBranches(ctx context.Context, g gitx.Runner) ([]refInfo, error) {
	const f = "%(refname)%1f%(objectname)%1f%(upstream:remotename)%1f%(upstream:remoteref)%1f%(committerdate:unix)%1f%(HEAD)%1f%(worktreepath)%1f%(contents:subject)"
	out, err := g.Run(ctx, "for-each-ref", "--format="+f, "refs/heads")
	if err != nil {
		return nil, err
	}
	var refs []refInfo
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		p := strings.Split(line, "\x1f")
		if len(p) < 8 {
			continue
		}
		ts, _ := strconv.ParseInt(p[4], 10, 64)
		refs = append(refs, refInfo{
			name: strings.TrimPrefix(p[0], "refs/heads/"), sha: p[1],
			remoteName: p[2], remoteRef: p[3], when: time.Unix(ts, 0).UTC(),
			current: p[5] == "*", wtPath: p[6], subject: p[7],
		})
	}
	return refs, nil
}

// resolveRemote picks the remote: explicit, "origin", or the only one.
func resolveRemote(ctx context.Context, g gitx.Runner, want string) (string, error) {
	out, err := g.String(ctx, "remote")
	if err != nil {
		return "", err
	}
	remotes := strings.Fields(out)
	if want != "" {
		for _, r := range remotes {
			if r == want {
				return want, nil
			}
		}
		return "", fmt.Errorf("remote %q not found", want)
	}
	for _, r := range remotes {
		if r == "origin" {
			return r, nil
		}
	}
	if len(remotes) == 1 {
		return remotes[0], nil
	}
	return "", fmt.Errorf("cannot pick a remote (have %v); pass --remote-name", remotes)
}

// resolveBase: explicit, then refs/remotes/<remote>/HEAD, then "main".
func resolveBase(ctx context.Context, g gitx.Runner, remote, want string) string {
	if want != "" {
		return want
	}
	out, err := g.String(ctx, "symbolic-ref", "--quiet", "refs/remotes/"+remote+"/HEAD")
	if err == nil {
		if b := strings.TrimPrefix(out, "refs/remotes/"+remote+"/"); b != "" && b != out {
			return b
		}
	}
	return "main"
}

// lsRemoteHeads returns branch name -> sha with one network call.
func lsRemoteHeads(ctx context.Context, g gitx.Runner, remote string) (map[string]string, error) {
	out, err := g.Run(ctx, "ls-remote", "--heads", remote)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if sha, ref, ok := strings.Cut(line, "\t"); ok {
			m[strings.TrimPrefix(ref, "refs/heads/")] = sha
		}
	}
	return m, nil
}

type worktreeInfo struct {
	path   string
	main   bool
	locked bool
	branch string
	prune  bool
}

func listWorktrees(ctx context.Context, g gitx.Runner) ([]worktreeInfo, error) {
	out, err := g.Run(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var wts []worktreeInfo
	var cur *worktreeInfo
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			wts = append(wts, worktreeInfo{path: realPath(strings.TrimPrefix(line, "worktree ")), main: len(wts) == 0})
			cur = &wts[len(wts)-1]
		case cur == nil:
		case strings.HasPrefix(line, "branch "):
			cur.branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case line == "locked" || strings.HasPrefix(line, "locked "):
			cur.locked = true
		case strings.HasPrefix(line, "prunable"):
			cur.prune = true
		}
	}
	return wts, nil
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// dirtyCount is the number of changed or untracked entries in a worktree.
func dirtyCount(ctx context.Context, path string) (int, error) {
	out, err := gitx.Runner{Dir: path}.Run(ctx, "status", "--porcelain=v1", "--untracked-files=normal")
	if err != nil {
		return 0, err
	}
	return len(bytes.FieldsFunc(out, func(r rune) bool { return r == '\n' })), nil
}

var stashRe = regexp.MustCompile(`^(?:WIP on|On) ([^:]+):`)

// stashCounts counts stashes by the branch they were made on.
func stashCounts(ctx context.Context, g gitx.Runner) map[string]int {
	out, err := g.Run(ctx, "stash", "list", "--format=%gs")
	m := map[string]int{}
	if err != nil {
		return m
	}
	for _, line := range strings.Split(string(out), "\n") {
		if mm := stashRe.FindStringSubmatch(line); mm != nil {
			m[mm[1]]++
		}
	}
	return m
}

// parallel runs fn for each index with at most n workers.
func parallel(n, count int, fn func(i int)) {
	if n < 1 {
		n = 1
	}
	var wg sync.WaitGroup
	idx := make(chan int)
	for w := 0; w < n; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range idx {
				fn(i)
			}
		}()
	}
	for i := 0; i < count; i++ {
		idx <- i
	}
	close(idx)
	wg.Wait()
}

// connectGitHub returns a PR source and the repository's default branch, or
// nil with a warning when GitHub cannot be used.
func connectGitHub(ctx context.Context, g gitx.Runner, o Options, remote string, res *Result) (*prSource, string) {
	if o.GitHub == nil {
		return nil, ""
	}
	warn := func(err error) (*prSource, string) {
		res.Warnings = append(res.Warnings, "GitHub unavailable, using git evidence only: "+err.Error())
		return nil, ""
	}
	url, err := g.String(ctx, "remote", "get-url", remote)
	if err != nil {
		return warn(err)
	}
	client, err := o.GitHub(url)
	if err != nil {
		return warn(err)
	}
	info, err := client.RepoInfo(ctx)
	if err != nil {
		return warn(err)
	}
	ttl := o.CacheTTL
	if ttl == 0 {
		ttl = 15 * time.Minute
	}
	dir := ""
	if common, err := g.String(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil {
		dir = filepath.Join(common, "gh-deadhead")
	}
	cached := &github.Cached{Inner: client, Dir: dir, TTL: ttl, Refresh: o.Refresh,
		Key: info.Host + "/" + info.Owner + "/" + info.Name}
	return &prSource{client: cached, owner: info.Owner, memo: map[string]github.Result{}}, info.DefaultBranch
}

// towerPins returns the branches Git Tower marks as pinned.
func towerPins(ctx context.Context, g gitx.Runner) map[string]bool {
	m := map[string]bool{}
	out, err := g.Run(ctx, "config", "-z", "--type=bool", "--get-regexp", `^branch\..*\.gtpinned$`)
	if err != nil {
		return m // exit 1 means none
	}
	for _, rec := range strings.Split(string(out), "\x00") {
		k, v, _ := strings.Cut(rec, "\n")
		if v == "true" {
			m[strings.TrimSuffix(strings.TrimPrefix(k, "branch."), ".gtpinned")] = true
		}
	}
	return m
}
