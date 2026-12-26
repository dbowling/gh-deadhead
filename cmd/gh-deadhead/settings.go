package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/dbowling/gh-deadhead/internal/config"
	"github.com/dbowling/gh-deadhead/internal/engine"
)

// stringList is a repeatable flag.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

// resolveSettings merges config files and environment, then lets the flags that
// were actually given win.
func resolveSettings(ctx context.Context, fs *flag.FlagSet, dir string) (config.Settings, error) {
	s, err := config.Load(config.Locate(ctx, dir), os.Getenv)
	if err != nil {
		return s, err
	}
	fs.Visit(func(f *flag.Flag) {
		v := f.Value.String()
		switch f.Name {
		case "base":
			s.Base = v
		case "remote-name":
			s.Remote = v
		case "remote":
			// A boolean in prune; an alias of --remote-name elsewhere.
			if b, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !b.IsBoolFlag() {
				s.Remote = v
			}
		case "confidence":
			s.Confidence = v
		case "stale":
			s.Stale = v
		case "icons":
			s.Icons = v
		case "no-fetch":
			s.Fetch = v != "true"
		case "protect":
			for _, p := range *f.Value.(*stringList) {
				s.Protect = append(s.Protect, config.Protect{Pattern: p, Source: "--protect"})
			}
		}
	})
	return s, nil
}

// engineOptions turns settings into analysis options.
func engineOptions(s config.Settings, dir string) (engine.Options, error) {
	lvl, err := engine.ParseLevel(s.Confidence)
	if err != nil {
		return engine.Options{}, err
	}
	stale, err := engine.ParseStale(s.Stale)
	if err != nil {
		return engine.Options{}, err
	}
	o := engine.Options{Stale: stale, Dir: dir, Base: s.Base, Remote: s.Remote, NoFetch: !s.Fetch,
		Threshold: lvl, IgnoreTowerPins: !s.RespectTowerPins}
	for _, p := range s.Protect {
		re, err := config.Glob(p.Pattern)
		if err != nil {
			return o, err
		}
		reason := fmt.Sprintf("matches %q from %s", p.Pattern, p.Source)
		if p.Comment != "" {
			reason += " (" + p.Comment + ")"
		}
		o.Protect = append(o.Protect, engine.Protection{Match: re.MatchString, Reason: reason})
	}
	return o, nil
}

func runConfig(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "init" {
		_, _ = fmt.Fprintln(stderr, "usage: gh deadhead config init [--global] [--stdout] [--force]")
		return exitUsage
	}
	fs := flag.NewFlagSet("config init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		global   = fs.Bool("global", false, "write ~/"+config.FileName)
		toStdout = fs.Bool("stdout", false, "print the sample")
		force    = fs.Bool("force", false, "overwrite an existing file")
		dir      = fs.String("C", "", "run as if started in `dir`")
	)
	if err := fs.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	if *toStdout {
		_, _ = fmt.Fprint(stdout, config.Sample)
		return exitOK
	}
	p := config.Locate(ctx, *dir)
	root := p.Repo
	if *global {
		root = p.Home
	}
	if root == "" {
		_, _ = fmt.Fprintln(stderr, "error: not in a git repository (use --global or --stdout)")
		return exitError
	}
	path := filepath.Join(root, config.FileName)
	if err := config.Init(path, *force); err != nil {
		_, _ = fmt.Fprintln(stderr, paint(stderr).red("error:"), err)
		return exitError
	}
	_, _ = fmt.Fprintln(stdout, "wrote", path)
	return exitOK
}
