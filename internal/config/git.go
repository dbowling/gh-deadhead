package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/dbowling/gh-deadhead/internal/gitx"
)

// Locate finds the config locations for the repository containing dir.
func Locate(ctx context.Context, dir string) Paths {
	var p Paths
	p.Home, _ = os.UserHomeDir()
	g := gitx.Runner{Dir: dir}
	p.Repo, _ = g.String(ctx, "rev-parse", "--show-toplevel")
	if out, err := g.String(ctx, "worktree", "list", "--porcelain"); err == nil {
		first, _, _ := strings.Cut(out, "\n")
		p.Main = strings.TrimPrefix(first, "worktree ")
	}
	return p
}

// State says how git sees the repository config file.
type State int

// States.
const (
	Untracked State = iota // neither tracked nor ignored: offer to ignore
	Ignored
	Tracked // shared with the team; ignoring would not apply
)

// FileState reports how git treats the config file at the top of the worktree.
func FileState(ctx context.Context, repo string) (State, error) {
	g := gitx.Runner{Dir: repo}
	if code, _, err := g.Status(ctx, "ls-files", "--error-unmatch", "--", FileName); err != nil {
		return Untracked, err
	} else if code == 0 {
		return Tracked, nil
	}
	code, _, err := g.Status(ctx, "check-ignore", "-q", "--", FileName)
	if err != nil {
		return Untracked, err
	}
	if code == 0 {
		return Ignored, nil
	}
	return Untracked, nil
}

// Ignore adds the config file to .gitignore, or to the private exclude file
// when local is true.
func Ignore(ctx context.Context, repo string, local bool) error {
	path := filepath.Join(repo, ".gitignore")
	if local {
		common, err := gitx.Runner{Dir: repo}.String(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil {
			return err
		}
		path = filepath.Join(common, "info", "exclude")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
	}
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(b) > 0 && b[len(b)-1] != '\n' {
		b = append(b, '\n')
	}
	return writeAtomic(path, append(b, "/"+FileName+"\n"...))
}
