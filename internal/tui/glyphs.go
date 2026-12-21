package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Glyphs is one icon set.
type Glyphs struct {
	Name                        string
	Checked, Unchecked, Blocked string
	Cursor, Branch, Warn, Pin   string
	Sep, Rule, Ellipsis, Dash   string
}

var (
	nerdGlyphs = Glyphs{Name: "nerd", Checked: "\uf14a", Unchecked: "\uf096", Blocked: "\uf023",
		Cursor: "\ue0b0", Branch: "\ue0a0", Warn: "\uf071", Pin: "\uf08d", Sep: "│", Rule: "─", Ellipsis: "…", Dash: "—"}
	unicodeGlyphs = Glyphs{Name: "unicode", Checked: "☑", Unchecked: "☐", Blocked: "⊘",
		Cursor: "▶", Branch: "⎇", Warn: "⚠", Pin: "⚑", Sep: "│", Rule: "─", Ellipsis: "…", Dash: "—"}
	asciiGlyphs = Glyphs{Name: "ascii", Checked: "[x]", Unchecked: "[ ]", Blocked: "[-]",
		Cursor: ">", Branch: "*", Warn: "!", Pin: "P", Sep: "|", Rule: "-", Ellipsis: "...", Dash: "-"}
)

// Env is what glyph detection looks at.
type Env struct {
	Getenv func(string) string
	// HasNerdFont reports whether a Nerd Font or Powerline font is installed.
	HasNerdFont func() bool
}

// DefaultEnv inspects the real system.
func DefaultEnv() Env { return Env{Getenv: os.Getenv, HasNerdFont: installedNerdFont} }

// ResolveGlyphs turns an icons setting (auto, nerd, unicode, ascii or empty)
// into a glyph set. GH_DEADHEAD_ICONS applies when the setting is empty.
func ResolveGlyphs(setting string, env Env) (Glyphs, error) {
	if setting == "" {
		setting = env.Getenv("GH_DEADHEAD_ICONS")
	}
	switch strings.ToLower(setting) {
	case "nerd":
		return nerdGlyphs, nil
	case "unicode":
		return unicodeGlyphs, nil
	case "ascii":
		return asciiGlyphs, nil
	case "", "auto":
	default:
		return Glyphs{}, fmt.Errorf("unknown icons setting %q (want auto, nerd, unicode or ascii)", setting)
	}
	if env.Getenv("TERM") == "dumb" || !utf8Locale(env.Getenv) {
		return asciiGlyphs, nil
	}
	if env.HasNerdFont() {
		return nerdGlyphs, nil
	}
	return unicodeGlyphs, nil
}

func utf8Locale(getenv func(string) string) bool {
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := getenv(k); v != "" {
			v = strings.ToLower(strings.ReplaceAll(v, "-", ""))
			return strings.Contains(v, "utf8")
		}
	}
	return false
}

func isNerdName(s string) bool {
	s = strings.ToLower(strings.NewReplacer(" ", "", "-", "", "_", "").Replace(s))
	return strings.Contains(s, "nerdfont") || strings.Contains(s, "powerline")
}

// installedNerdFont only proves a font is installed, not that the terminal
// uses it; that is why the icons setting exists.
func installedNerdFont() bool {
	if path, err := exec.LookPath("fc-list"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, path, ":", "family").Output(); err == nil && isNerdName(string(out)) {
			return true
		}
	}
	home, _ := os.UserHomeDir()
	var dirs []string
	if runtime.GOOS == "darwin" {
		dirs = []string{filepath.Join(home, "Library/Fonts"), "/Library/Fonts", "/System/Library/Fonts"}
	} else {
		dirs = []string{filepath.Join(home, ".fonts"), filepath.Join(home, ".local/share/fonts"), "/usr/share/fonts", "/usr/local/share/fonts"}
	}
	for _, d := range dirs {
		found := false
		_ = filepath.WalkDir(d, func(_ string, e os.DirEntry, err error) error {
			if err == nil && isNerdName(e.Name()) {
				found = true
				return filepath.SkipAll
			}
			return nil
		})
		if found {
			return true
		}
	}
	return false
}
