package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/github"
)

func runList(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		asJSON  = fs.Bool("json", false, "print JSON")
		base    = fs.String("base", "", "base branch (default: remote HEAD, then main)")
		remote  = fs.String("remote-name", "", "git remote (default: origin)")
		noFetch = fs.Bool("no-fetch", false, "do not fetch the base branch first")
		conf    = fs.String("confidence", "safe", "threshold: safe, behind-remote or risky")
		dir     = fs.String("C", "", "run as if started in `dir`")
		noGH    = fs.Bool("no-github", false, "use git evidence only")
		refresh = fs.Bool("refresh", false, "ignore cached pull request data")
	)
	fs.StringVar(remote, "remote", "", "deprecated alias of --remote-name")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitUsage
	}
	lvl, err := engine.ParseLevel(*conf)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitUsage
	}
	opts := engine.Options{Dir: *dir, Base: *base, Remote: *remote, NoFetch: *noFetch, Threshold: lvl, Refresh: *refresh}
	if !*noGH {
		opts.GitHub = func(url string) (github.Client, error) { return github.NewFromRemoteURL(url) }
	}
	res, err := engine.Analyze(ctx, opts)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "error:", err)
		return exitError
	}
	for _, w := range res.Warnings {
		_, _ = fmt.Fprintln(stderr, "warning:", w)
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			_, _ = fmt.Fprintln(stderr, "error:", err)
			return exitError
		}
		return exitOK
	}
	printList(stdout, res)
	return exitOK
}

func printList(w io.Writer, res *engine.Result) {
	_, _ = fmt.Fprintf(w, "base: %s   threshold: %s\n", res.BaseRef, res.Threshold)
	titles := map[engine.Group]string{
		engine.GroupClearly: "Clearly merged", engine.GroupProbably: "Probably merged", engine.GroupNotInMain: "Not in main",
	}
	for _, g := range []engine.Group{engine.GroupClearly, engine.GroupProbably, engine.GroupNotInMain} {
		var rows []*engine.Branch
		for _, b := range res.Branches {
			if b.Group == g {
				rows = append(rows, b)
			}
		}
		_, _ = fmt.Fprintf(w, "\n%s (%d)\n", titles[g], len(rows))
		for _, b := range rows {
			mark := " "
			if b.Preselected {
				mark = "*"
			}
			why := b.Reason
			if len(b.Evidence) > 0 {
				why = b.Evidence[len(b.Evidence)-1].Detail
			}
			pr := ""
			if b.PR != nil {
				pr = fmt.Sprintf("#%d", b.PR.Number)
			}
			_, _ = fmt.Fprintf(w, " %s %-14s %-32s %-6s %5s  %s\n", mark, b.Level, b.Name, pr, age(b.LastCommit), why)
			if len(b.Blockers) > 0 {
				_, _ = fmt.Fprintf(w, "      blocked: %s\n", strings.Join(b.Blockers, "; "))
			}
			for _, x := range b.Warnings {
				_, _ = fmt.Fprintf(w, "      warning: %s\n", x)
			}
		}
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
