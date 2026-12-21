package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/cli/go-gh/v2/pkg/term"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/prune"
	"github.com/dbowling/gh-deadhead/internal/stash"
	"github.com/dbowling/gh-deadhead/internal/tui"
)

// printable strips terminal control characters from repository-controlled text.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, s)
}

const stashUsage = `usage:
  gh deadhead stash                            browse stashes (lists when not a terminal)
  gh deadhead stash list [--json] [--sort date|branch] [--group]
  gh deadhead stash show [--diff] <index|sha>
  gh deadhead stash drop [--dry-run] [--yes] <index|sha>...
Restore a dropped stash with 'gh deadhead undo'.`

func runStash(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	sub := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	if !slices.Contains([]string{"", "list", "show", "drop"}, sub) {
		_, _ = fmt.Fprintln(stderr, stashUsage)
		return exitUsage
	}
	fs := flag.NewFlagSet("stash", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		_        = fs.String("base", "", "base branch")
		_        = fs.String("remote-name", "", "git remote (default: origin)")
		_        = fs.Bool("no-fetch", false, "do not fetch the base branch first")
		_        = fs.String("confidence", "safe", "threshold for the prunable flag")
		_        = fs.String("icons", "", "auto, nerd, unicode or ascii")
		dir      = fs.String("C", "", "run as if started in `dir`")
		noGH     = fs.Bool("no-github", false, "use git evidence only")
		refresh  = fs.Bool("refresh", false, "ignore cached pull request data")
		asJSON   = fs.Bool("json", false, "list: print JSON")
		order    = fs.String("sort", "date", "list: date or branch")
		group    = fs.Bool("group", false, "list: group by branch")
		showDiff = fs.Bool("diff", false, "show: include patches")
		dryRun   = fs.Bool("dry-run", false, "drop: change nothing")
		yes      = fs.Bool("yes", false, "drop: do not ask")
	)
	fs.Var(&stringList{}, "protect", "protected branches are not prunable")
	// Accept flags before and after the selectors.
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			if err == flag.ErrHelp {
				return exitOK
			}
			return exitUsage
		}
		if fs.NArg() == 0 {
			break
		}
		rest, args = append(rest, fs.Arg(0)), fs.Args()[1:]
	}
	if (*order != "date" && *order != "branch") ||
		((sub == "" || sub == "list") && len(rest) != 0) || (sub == "show" && len(rest) != 1) || (sub == "drop" && len(rest) == 0) {
		_, _ = fmt.Fprintln(stderr, stashUsage)
		return exitUsage
	}
	fail := func(err error) int {
		_, _ = fmt.Fprintln(stderr, "error:", err)
		return exitError
	}
	s, err := resolveSettings(ctx, fs, *dir)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitUsage
	}
	opts, err := engineOptions(s, *dir)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitUsage
	}
	opts.Refresh = *refresh
	if !*noGH {
		opts.GitHub = newGitHub
	}
	annotate := func(ctx context.Context, list []stash.Stash) ([]stash.Stash, error) {
		res, err := engine.Analyze(ctx, opts)
		if err != nil {
			return list, err
		}
		return stash.Annotate(ctx, *dir, list, res)
	}

	f, isFile := stdout.(*os.File)
	if sub == "" && isFile && term.IsTerminal(f) && interactive() {
		glyphs, err := tui.ResolveGlyphs(s.Icons, tui.DefaultEnv())
		if err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return exitUsage
		}
		model := tui.NewStash(ctx, tui.StashConfig{
			Glyphs:   glyphs,
			Load:     func(ctx context.Context) ([]stash.Stash, error) { return stash.List(ctx, *dir) },
			Annotate: annotate,
			Diff: func(ctx context.Context, s stash.Stash, f stash.File) (string, error) {
				return stash.Diff(ctx, *dir, s, f)
			},
			Drop: func(ctx context.Context, shas []string) (prune.StashReport, error) {
				return prune.DropStashes(ctx, *dir, shas)
			},
		})
		if _, err := tea.NewProgram(model, tea.WithContext(ctx), tea.WithInput(os.Stdin), tea.WithOutput(stdout)).Run(); err != nil {
			return fail(err)
		}
		if err := model.Err(); err != nil {
			return fail(err)
		}
		return exitOK
	}

	list, err := stash.List(ctx, *dir)
	if err != nil {
		return fail(err)
	}
	// Choose stashes by their listed position before anything slow happens.
	var chosen []stash.Stash
	for _, sel := range rest {
		x, err := selectStash(list, sel)
		if err != nil {
			return fail(err)
		}
		chosen = append(chosen, x)
	}
	if len(list) > 0 {
		if annotated, err := annotate(ctx, list); err != nil {
			_, _ = fmt.Fprintln(stderr, "warning: branch flags unavailable:", err)
		} else {
			list = annotated
			for i := range chosen {
				chosen[i] = list[chosen[i].Index]
			}
		}
	}

	switch sub {
	case "show":
		x := chosen[0]
		printStash(stdout, x)
		for _, file := range x.Files {
			_, _ = fmt.Fprintf(stdout, "  %-9s %s %s\n", file.Part, file.Status, printable(file.Path))
		}
		if *showDiff {
			for _, file := range x.Files {
				text, err := stash.Diff(ctx, *dir, x, file)
				if err != nil {
					return fail(err)
				}
				_, _ = fmt.Fprintf(stdout, "\n=== %s: %s\n", file.Part, printable(file.Path))
				for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
					_, _ = fmt.Fprintln(stdout, printable(strings.ReplaceAll(line, "\t", "    ")))
				}
			}
		}
		return exitOK
	case "drop":
		return dropStashes(ctx, *dir, chosen, *dryRun, *yes, stdout, stderr)
	}
	tui.SortStashes(list, *order == "branch", *group)
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(list); err != nil {
			return fail(err)
		}
		return exitOK
	}
	last := "\x00"
	for _, x := range list {
		if *group && x.Branch != last {
			last = x.Branch
			_, _ = fmt.Fprintf(stdout, "%s\n", tui.BranchLabel(x))
		}
		printStash(stdout, x)
	}
	if len(list) == 0 {
		_, _ = fmt.Fprintln(stdout, "no stashes")
	}
	return exitOK
}

func printStash(w io.Writer, x stash.Stash) {
	_, _ = fmt.Fprintf(w, "%3d  %s  %s  %s  %d file(s)  %s\n", x.Index, shortSHA(x.SHA),
		x.Time.Local().Format("2006-01-02"), printable(tui.BranchLabel(x)), x.FileCount, printable(x.Subject))
	if flags := tui.StashFlags(x); len(flags) > 0 {
		_, _ = fmt.Fprintf(w, "       %s\n", strings.Join(flags, ", "))
	}
}

// selectStash accepts a list index or a commit ID prefix.
func selectStash(list []stash.Stash, sel string) (stash.Stash, error) {
	sel = strings.TrimSuffix(strings.TrimPrefix(sel, "stash@{"), "}")
	if n, err := strconv.Atoi(sel); err == nil && len(sel) < 4 {
		if n >= 0 && n < len(list) {
			return list[n], nil
		}
		return stash.Stash{}, fmt.Errorf("no stash %s", sel)
	}
	var found []stash.Stash
	for _, x := range list {
		if len(sel) >= 4 && strings.HasPrefix(x.SHA, strings.ToLower(sel)) {
			found = append(found, x)
		}
	}
	for _, x := range found {
		if x.SHA != found[0].SHA {
			return stash.Stash{}, fmt.Errorf("%q matches more than one stash", sel)
		}
	}
	if len(found) == 0 {
		return stash.Stash{}, fmt.Errorf("no stash %q", sel)
	}
	return found[0], nil
}

func dropStashes(ctx context.Context, dir string, chosen []stash.Stash, dryRun, yes bool, stdout, stderr io.Writer) int {
	var shas []string
	seen := map[int]bool{}
	_, _ = fmt.Fprintln(stdout, "Stashes to drop:")
	for _, x := range chosen {
		if !seen[x.Index] {
			seen[x.Index] = true
			shas = append(shas, x.SHA)
			printStash(stdout, x)
		}
	}
	switch {
	case dryRun:
		return exitOK
	case yes:
	case !interactive():
		_, _ = fmt.Fprintln(stderr, "not a terminal: pass --yes to drop, or --dry-run to preview")
		return exitUnconfirmed
	default:
		_, _ = fmt.Fprintf(stdout, "\nDrop %d stash(es)? [y/N] ", len(shas))
		line, _ := bufio.NewReader(stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			_, _ = fmt.Fprintln(stdout, "nothing dropped")
			return exitUnconfirmed
		}
	}
	rep, err := prune.DropStashes(ctx, dir, shas)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "error:", err)
		return exitError
	}
	for _, e := range rep.Dropped {
		_, _ = fmt.Fprintf(stdout, "dropped %s; restore with: gh deadhead undo %s\n", shortSHA(e.SHA), e.Name)
	}
	for _, x := range rep.Failed {
		_, _ = fmt.Fprintf(stderr, "not dropped: %s: %s\n", x.Name, x.Reason)
	}
	if len(rep.Failed) > 0 {
		return exitPartial
	}
	return exitOK
}
