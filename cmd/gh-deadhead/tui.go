package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"
	"github.com/cli/go-gh/v2/pkg/browser"
	"github.com/cli/go-gh/v2/pkg/term"

	"github.com/dbowling/gh-deadhead/internal/config"
	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/prune"
	"github.com/dbowling/gh-deadhead/internal/tui"
)

func runTUI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("gh deadhead", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		_       = fs.String("base", "", "base branch (default: the GitHub default branch)")
		_       = fs.String("remote-name", "", "git remote (default: origin)")
		_       = fs.Bool("no-fetch", false, "do not fetch the base branch first")
		_       = fs.String("confidence", "safe", "threshold: safe, behind-remote or risky")
		dir     = fs.String("C", "", "run as if started in `dir`")
		noGH    = fs.Bool("no-github", false, "use git evidence only")
		refresh = fs.Bool("refresh", false, "ignore cached pull request data")
		_       = fs.String("icons", "", "auto, nerd, unicode or ascii (default: GH_DEADHEAD_ICONS, then auto)")
	)
	fs.String("remote", "", "deprecated alias of --remote-name")
	fs.String("stale", "", "mark unmerged branches untouched this long, such as 90d")
	fs.Var(&stringList{}, "protect", "never delete branches matching `glob` (repeatable)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	s, err := resolveSettings(ctx, fs, *dir)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitUsage
	}
	first, err := engineOptions(s, *dir)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitUsage
	}
	lvl := first.Threshold
	glyphs, err := tui.ResolveGlyphs(s.Icons, tui.DefaultEnv())
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitUsage
	}
	if f, ok := stdout.(*os.File); !ok || !term.IsTerminal(f) || !term.IsTerminal(os.Stdin) {
		_, _ = fmt.Fprintln(stderr, "the interactive view needs a terminal; use 'gh deadhead list'")
		return exitUsage
	}

	var baseRef atomic.Value
	var pager func(*engine.Branch, engine.File, bool) *osexec.Cmd
	if s.Pager {
		pager = tui.PagerCommand(*dir, func() string { v, _ := baseRef.Load().(string); return v })
	}
	b := browser.New("", io.Discard, io.Discard)
	model := tui.New(ctx, tui.Config{
		Glyphs: glyphs, Threshold: lvl, Open: b.Browse,
		Plan: func(ctx context.Context, res *engine.Result, names []string, remote bool, lvl engine.Level) prune.Plan {
			p := prune.Build(ctx, *dir, res, names)
			if remote {
				p = prune.AddRemote(ctx, *dir, res, p, lvl)
			}
			return p
		},
		Delete: func(ctx context.Context, res *engine.Result, p prune.Plan) (prune.Report, error) {
			return prune.Execute(ctx, *dir, res, p)
		},
		Diff: tui.GitDiff(*dir, func() string { s, _ := baseRef.Load().(string); return s }),
		Protect: func(ctx context.Context, branch, comment string) (config.State, error) {
			root := config.Locate(ctx, *dir).Repo
			if root == "" {
				return 0, fmt.Errorf("no worktree to hold %s", config.FileName)
			}
			if err := config.AddProtect(filepath.Join(root, config.FileName), branch, comment); err != nil {
				return 0, err
			}
			return config.FileState(ctx, root)
		},
		Ignore: func(ctx context.Context, local bool) error {
			return config.Ignore(ctx, config.Locate(ctx, *dir).Repo, local)
		},
		Pager: pager,
		Load: func(ctx context.Context, onList func([]engine.Branch)) (*engine.Result, error) {
			// Read the settings again: protecting a branch changes them.
			s, err := resolveSettings(ctx, fs, *dir)
			if err != nil {
				return nil, err
			}
			o, err := engineOptions(s, *dir)
			if err != nil {
				return nil, err
			}
			o.Refresh = *refresh
			if !*noGH {
				o.GitHub = newGitHub
			}
			o.OnList = onList
			res, err := engine.Analyze(ctx, o)
			if res != nil {
				baseRef.Store(res.BaseSHA)
			}
			return res, err
		},
	})
	if _, err := tea.NewProgram(model, tea.WithContext(ctx)).Run(); err != nil {
		_, _ = fmt.Fprintln(stderr, paint(stderr).red("error:"), err)
		return exitError
	}
	if err := model.Err(); err != nil {
		_, _ = fmt.Fprintln(stderr, paint(stderr).red("error:"), err)
		return exitError
	}
	return exitOK
}
