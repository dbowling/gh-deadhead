// Command gh-deadhead is a GitHub CLI extension that prunes merged branches.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/dbowling/gh-deadhead/internal/version"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	for _, a := range args {
		switch a {
		case "--version", "-v", "version":
			_, _ = fmt.Fprintf(stdout, "gh-deadhead %s\n", version.Version)
			return 0
		case "--help", "-h", "help":
			usage(stdout)
			return 0
		}
	}
	usage(stderr)
	return 2
}

func usage(w io.Writer) {
	_, _ = fmt.Fprint(w, `gh deadhead - safely prune merged local git branches

Usage:
  gh deadhead [flags]
  gh deadhead --version

Flags:
  -h, --help      show help
  -v, --version   show version
`)
}
