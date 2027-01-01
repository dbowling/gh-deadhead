package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dbowling/gh-deadhead/internal/engine"
)

func runList(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		asJSON  = fs.Bool("json", false, "print JSON")
		_       = fs.String("base", "", "base branch (default: remote HEAD, then main)")
		_       = fs.String("remote-name", "", "git remote (default: origin)")
		_       = fs.Bool("no-fetch", false, "do not fetch the base branch first")
		_       = fs.String("confidence", "safe", "threshold: safe, behind-remote or risky")
		dir     = fs.String("C", "", "run as if started in `dir`")
		noGH    = fs.Bool("no-github", false, "use git evidence only")
		refresh = fs.Bool("refresh", false, "ignore cached pull request data")
	)
	fs.String("remote", "", "deprecated alias of --remote-name")
	fs.String("stale", "", "mark unmerged branches untouched this long, such as 90d")
	staleOnly := fs.Bool("stale-only", false, "show only stale branches (needs --stale or the stale setting)")
	order := fs.String("sort", "level", "order within a group: level, age (oldest first) or name")
	fs.Var(&stringList{}, "protect", "never delete branches matching `glob` (repeatable)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitUsage
	}
	if *order != "level" && *order != "age" && *order != "name" {
		_, _ = fmt.Fprintln(stderr, "--sort must be level, age or name")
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
	if *staleOnly && opts.Stale == 0 {
		_, _ = fmt.Fprintln(stderr, "--stale-only needs --stale or the stale setting")
		return exitUsage
	}
	opts.Refresh = *refresh
	if !*noGH {
		opts.GitHub = newGitHub
	}
	res, err := engine.Analyze(ctx, opts)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, paint(stderr).red("error:"), err)
		return exitError
	}
	for _, w := range res.Warnings {
		_, _ = fmt.Fprintln(stderr, paint(stderr).yellow("warning:"), w)
	}
	if *staleOnly {
		res.Branches = slices.DeleteFunc(res.Branches, func(b *engine.Branch) bool { return !b.Stale })
	}
	sortBranches(res.Branches, *order)
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			_, _ = fmt.Fprintln(stderr, paint(stderr).red("error:"), err)
			return exitError
		}
		return exitOK
	}
	printList(stdout, res)
	return exitOK
}

func printList(w io.Writer, res *engine.Result) {
	c := paint(w)
	_, _ = fmt.Fprintf(w, "%s %s   %s %s\n", c.dim("base:"), c.cyan(res.BaseRef), c.dim("threshold:"), c.level(res.Threshold, res.Threshold.String()))
	titles := map[engine.Group]string{
		engine.GroupClearly: "Clearly merged", engine.GroupProbably: "Probably merged", engine.GroupNotInMain: "Not in main",
	}
	tint := map[engine.Group]func(string) string{
		engine.GroupClearly: c.green, engine.GroupProbably: c.yellow, engine.GroupNotInMain: c.magenta,
	}
	for _, g := range []engine.Group{engine.GroupClearly, engine.GroupProbably, engine.GroupNotInMain} {
		var rows []*engine.Branch
		for _, b := range res.Branches {
			if b.Group == g {
				rows = append(rows, b)
			}
		}
		_, _ = fmt.Fprintf(w, "\n%s\n", c.bold(tint[g](fmt.Sprintf("%s (%d)", titles[g], len(rows)))))
		for _, b := range rows {
			mark := " "
			if b.Preselected {
				mark = c.green("*")
			}
			why := b.Reason
			if len(b.Evidence) > 0 {
				why = b.Evidence[len(b.Evidence)-1].Detail
			}
			why = c.dim(why)
			if b.Stale {
				why = c.yellow("stale:") + " " + why
			}
			pr := ""
			if b.PR != nil {
				pr = fmt.Sprintf("#%d", b.PR.Number)
			}
			_, _ = fmt.Fprintf(w, " %s %s %s %s %5s  %s\n", mark, c.level(b.Level, fmt.Sprintf("%-14s", b.Level)),
				c.bold(fmt.Sprintf("%-32s", b.Name)), c.cyan(fmt.Sprintf("%-6s", pr)), age(b.LastCommit), why)
			if len(b.Blockers) > 0 {
				_, _ = fmt.Fprintf(w, "      %s %s\n", c.red("blocked:"), strings.Join(b.Blockers, "; "))
			}
			for _, x := range b.Warnings {
				_, _ = fmt.Fprintf(w, "      %s %s\n", c.yellow("warning:"), x)
			}
		}
	}
}

// sortBranches reorders the list; level is the order the engine returns.
func sortBranches(list []*engine.Branch, by string) {
	switch by {
	case "name":
		sort.SliceStable(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	case "age":
		sort.SliceStable(list, func(i, j int) bool { return list[i].LastCommit.Before(list[j].LastCommit) })
	}
}

func age(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 90*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
	return fmt.Sprintf("%dmo", int(d.Hours()/24/30))
}
