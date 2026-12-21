package tui

import (
	"context"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/gitx"
)

// GitDiff reads a file's diff for a branch. baseRef is the remote-tracking base.
func GitDiff(dir string, baseRef func() string) func(context.Context, *engine.Branch, engine.File, bool) (string, error) {
	return func(ctx context.Context, b *engine.Branch, f engine.File, vsBase bool) (string, error) {
		from := b.MergeBase
		if vsBase {
			from = baseRef()
		}
		args := []string{"--literal-pathspecs", "diff", "--no-color", "--no-ext-diff", "--no-textconv", "-M", from, b.Tip, "--", f.Path}
		if f.OldPath != "" {
			args = append(args, f.OldPath)
		}
		out, err := gitx.Runner{Dir: dir}.Run(ctx, args...)
		return string(out), err
	}
}
