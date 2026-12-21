// Command gh-deadhead is a GitHub CLI extension that prunes merged branches.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/dbowling/gh-deadhead/internal/version"
)

// Exit codes.
const (
	exitOK    = 0
	exitError = 1 // runtime failure
	exitUsage = 2 // bad flags or arguments
)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return runTUI(ctx, args, stdout, stderr)
	}
	switch args[0] {
	case "--version", "-v", "version":
		_, _ = fmt.Fprintf(stdout, "gh-deadhead %s\n", version.Version)
		return exitOK
	case "--help", "-h", "help":
		usage(stdout)
		return exitOK
	case "list":
		return runList(ctx, args[1:], stdout, stderr)
	}
	if strings.HasPrefix(args[0], "-") {
		return runTUI(ctx, args, stdout, stderr)
	}
	_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
	usage(stderr)
	return exitUsage
}

func usage(w io.Writer) {
	_, _ = fmt.Fprint(w, `gh deadhead - safely prune merged local git branches

Usage:
  gh deadhead [flags]                 browse branches in a terminal UI
  gh deadhead list [--json] [flags]   classify local branches with evidence
  gh deadhead --version

Exit codes:
  0  success
  1  runtime error (not a repo, git too old, base not found, ...)
  2  usage error

Run 'gh deadhead list -h' or 'gh deadhead --no-fetch -h' for flags.
`)
}
