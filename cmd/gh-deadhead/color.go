package main

import (
	"io"
	"os"

	"github.com/cli/go-gh/v2/pkg/term"

	"github.com/dbowling/gh-deadhead/internal/engine"
)

// painter adds the terminal's own 16 ANSI colors, or nothing when off.
type painter bool

// paint decides whether output to w is colored: only on a terminal, unless
// NO_COLOR, CLICOLOR=0 or TERM=dumb turn it off or CLICOLOR_FORCE turns it on.
func paint(w io.Writer) painter {
	f, ok := w.(*os.File)
	return painter(useColor(ok && term.IsTerminal(f), os.Getenv))
}

func useColor(tty bool, getenv func(string) string) bool {
	if getenv("NO_COLOR") != "" {
		return false
	}
	if v := getenv("CLICOLOR_FORCE"); v != "" && v != "0" {
		return true
	}
	return tty && getenv("CLICOLOR") != "0" && getenv("TERM") != "dumb"
}

func (p painter) sgr(code, s string) string {
	if !p || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (p painter) bold(s string) string    { return p.sgr("1", s) }
func (p painter) dim(s string) string     { return p.sgr("2", s) }
func (p painter) red(s string) string     { return p.sgr("31", s) }
func (p painter) green(s string) string   { return p.sgr("32", s) }
func (p painter) yellow(s string) string  { return p.sgr("33", s) }
func (p painter) magenta(s string) string { return p.sgr("35", s) }
func (p painter) cyan(s string) string    { return p.sgr("36", s) }

// level colors s, which may be padded, by confidence.
func (p painter) level(l engine.Level, s string) string {
	switch l {
	case engine.LevelSafe:
		return p.green(s)
	case engine.LevelBehindRemote:
		return p.yellow(s)
	case engine.LevelRisky:
		return p.red(s)
	}
	return p.dim(s)
}
