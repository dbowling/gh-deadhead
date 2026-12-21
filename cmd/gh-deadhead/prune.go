package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/cli/go-gh/v2/pkg/term"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/github"
	"github.com/dbowling/gh-deadhead/internal/prune"
)

// Replaced by tests.
var (
	stdin       io.Reader = os.Stdin
	interactive           = func() bool { return term.IsTerminal(os.Stdin) }
	newGitHub             = func(url string) (github.Client, error) { return github.NewFromRemoteURL(url) }
)

func runPrune(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("prune", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		_       = fs.String("confidence", "safe", "delete branches at or above: safe, behind-remote or risky")
		dryRun  = fs.Bool("dry-run", false, "print what would be deleted and change nothing")
		yes     = fs.Bool("yes", false, "do not ask for confirmation")
		remotes = fs.Bool("remote", false, "also delete the remote branches (asked about separately)")
		_       = fs.String("base", "", "base branch (default: the GitHub default branch)")
		_       = fs.String("remote-name", "", "git remote (default: origin)")
		_       = fs.Bool("no-fetch", false, "do not fetch the base branch first")
		noGH    = fs.Bool("no-github", false, "use git evidence only")
		refresh = fs.Bool("refresh", false, "ignore cached pull request data")
		dir     = fs.String("C", "", "run as if started in `dir`")
	)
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
	opts, err := engineOptions(s, *dir)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitUsage
	}
	lvl := opts.Threshold
	opts.Refresh = *refresh
	if !*noGH {
		opts.GitHub = newGitHub
	}
	res, err := engine.Analyze(ctx, opts)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "error:", err)
		return exitError
	}
	for _, w := range res.Warnings {
		_, _ = fmt.Fprintln(stderr, "warning:", w)
	}
	var names []string
	for _, b := range res.Branches {
		if b.Group != engine.GroupNotInMain && b.Level >= lvl {
			names = append(names, b.Name)
		}
	}
	plan := prune.Build(ctx, *dir, res, names)
	if *remotes {
		plan = prune.AddRemote(ctx, *dir, res, plan, lvl)
	}
	printPlan(stdout, lvl, plan)
	switch {
	case len(plan.Items) == 0 || *dryRun:
		return exitOK
	case *yes:
	case !interactive():
		_, _ = fmt.Fprintln(stderr, "refusing to delete without a terminal; pass --yes (or --dry-run)")
		return exitUnconfirmed
	default:
		in := bufio.NewReader(stdin)
		ask := func(question string) bool {
			_, _ = fmt.Fprintf(stdout, "\n%s [y/N] ", question)
			line, _ := in.ReadString('\n')
			a := strings.ToLower(strings.TrimSpace(line))
			return a == "y" || a == "yes"
		}
		if !ask(fmt.Sprintf("Delete %d local branch(es)?", len(plan.Items))) {
			_, _ = fmt.Fprintln(stdout, "nothing deleted")
			return exitUnconfirmed
		}
		if len(plan.Remote) > 0 && !ask(fmt.Sprintf("Also delete %d branch(es) on %s?", len(plan.Remote), plan.Remotes)) {
			plan.Remote = nil
			_, _ = fmt.Fprintln(stdout, "keeping the remote branches")
		}
	}
	rep, err := prune.Execute(ctx, *dir, res, plan)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "error:", err)
		return exitError
	}
	for _, e := range rep.Deleted {
		_, _ = fmt.Fprintf(stdout, "deleted %s (was %s); restore with: gh deadhead undo %s\n", e.Name, shortSHA(e.SHA), e.Name)
	}
	for _, f := range rep.Failed {
		_, _ = fmt.Fprintf(stderr, "not deleted: %s: %s\n", f.Name, f.Reason)
	}
	for _, e := range rep.DeletedRemote {
		_, _ = fmt.Fprintf(stdout, "deleted %s/%s (was %s); restore with: gh deadhead undo --remote %s\n", e.Remote, e.Name, shortSHA(e.SHA), e.Name)
	}
	for _, f := range rep.FailedRemote {
		_, _ = fmt.Fprintf(stderr, "remote branch not deleted: %s: %s\n", f.Name, f.Reason)
	}
	if len(rep.Failed) > 0 || len(rep.FailedRemote) > 0 {
		return exitPartial
	}
	return exitOK
}

func shortSHA(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func printPlan(w io.Writer, lvl engine.Level, p prune.Plan) {
	_, _ = fmt.Fprintf(w, "Local branches to delete (threshold %s): %d\n", lvl, len(p.Items))
	for _, it := range p.Items {
		pr := ""
		if it.PR != 0 {
			pr = fmt.Sprintf(" #%d", it.PR)
		}
		_, _ = fmt.Fprintf(w, "  %s  %s  %s%s  %s\n", it.Name, shortSHA(it.SHA), it.Level, pr, it.Proof)
		for _, x := range it.Warnings {
			_, _ = fmt.Fprintf(w, "      warning: %s\n", x)
		}
	}
	if wts := p.Worktrees(); len(wts) > 0 {
		_, _ = fmt.Fprintf(w, "Worktrees to remove: %d\n", len(wts))
		for _, it := range wts {
			_, _ = fmt.Fprintf(w, "  %s  (%s)\n", it.Worktree, it.Name)
			if it.Ignored > 0 {
				_, _ = fmt.Fprintf(w, "      warning: also deletes %d ignored file(s) or folder(s), which undo cannot restore\n", it.Ignored)
			}
		}
	}
	if p.Remotes != "" {
		_, _ = fmt.Fprintf(w, "Remote branches to delete on %s: %d\n", p.Remotes, len(p.Remote))
		for _, r := range p.Remote {
			_, _ = fmt.Fprintf(w, "  %s  %s  %s\n", r.Branch, shortSHA(r.SHA), r.Level)
			for _, x := range r.Warnings {
				_, _ = fmt.Fprintf(w, "      warning: %s\n", x)
			}
		}
		if len(p.RemoteSkipped) > 0 {
			_, _ = fmt.Fprintf(w, "Remote branches kept: %d\n", len(p.RemoteSkipped))
			for _, s := range p.RemoteSkipped {
				_, _ = fmt.Fprintf(w, "  %s: %s\n", s.Name, s.Reason)
			}
		}
	}
	if len(p.Skipped) > 0 {
		_, _ = fmt.Fprintf(w, "Skipped: %d\n", len(p.Skipped))
		for _, s := range p.Skipped {
			_, _ = fmt.Fprintf(w, "  %s: %s\n", s.Name, s.Reason)
		}
	}
}

func runUndo(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("undo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		purge = fs.Bool("purge", false, "remove undo data older than --days")
		days  = fs.Int("days", prune.DefaultRetentionDays, "age in days for --purge")
		dir   = fs.String("C", "", "run as if started in `dir`")
		onRem = fs.Bool("remote", false, "restore the deleted remote branch of that name (pushes)")
	)
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitUsage
	}
	// Only purging reads the config: a broken file must not block a restore.
	if *purge && !flagGiven(fs, "days") {
		s, err := resolveSettings(ctx, fs, *dir)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return exitUsage
		}
		*days = s.UndoRetentionDays
	}
	if fs.NArg() > 1 || (*purge && fs.NArg() > 0) || *days < 0 {
		_, _ = fmt.Fprintln(stderr, "usage: gh deadhead undo [--remote] [<branch>|<number>] | undo --purge [--days N]")
		return exitUsage
	}
	fail := func(err error) int {
		_, _ = fmt.Fprintln(stderr, "error:", err)
		return exitError
	}
	if *purge {
		n, err := prune.Purge(ctx, *dir, *days, time.Now())
		if err != nil {
			return fail(err)
		}
		_, _ = fmt.Fprintf(stdout, "purged %d undo ref(s) older than %d days\n", n, *days)
		return exitOK
	}
	entries, err := prune.ReadLog(ctx, *dir)
	if err != nil {
		return fail(err)
	}
	if fs.NArg() == 0 {
		if len(entries) == 0 {
			_, _ = fmt.Fprintln(stdout, "nothing to undo")
		}
		for i := len(entries) - 1; i >= 0; i-- {
			e := entries[i]
			extra := ""
			if e.PR != 0 {
				extra = fmt.Sprintf("  #%d", e.PR)
			}
			if e.Kind == prune.KindRemote {
				extra += "  (on " + e.Remote + ")"
			}
			if e.Kind == prune.KindStash {
				extra += "  " + printable(e.Message)
			}
			if e.Worktree != "" {
				extra += "  worktree " + e.Worktree
			}
			_, _ = fmt.Fprintf(stdout, "%3d  %s  %s  %s%s\n", len(entries)-i, e.Time.Local().Format("2006-01-02 15:04"), shortSHA(e.SHA), e.Name, extra)
		}
		return exitOK
	}
	e, err := prune.Find(entries, fs.Arg(0), *onRem)
	if err != nil {
		return fail(err)
	}
	if err := prune.Restore(ctx, *dir, e); err != nil {
		return fail(err)
	}
	_, _ = fmt.Fprintf(stdout, "restored %s at %s\n", e.Name, shortSHA(e.SHA))
	if e.Worktree != "" {
		_, _ = fmt.Fprintf(stdout, "its worktree was not recreated; run: git worktree add %q %q\n", e.Worktree, e.Name)
	}
	return exitOK
}

func flagGiven(fs *flag.FlagSet, name string) bool {
	given := false
	fs.Visit(func(f *flag.Flag) { given = given || f.Name == name })
	return given
}
