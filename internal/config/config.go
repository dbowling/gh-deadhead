// Package config reads .gh-deadhead.yml files and environment variables, and
// edits the repository file without losing its comments.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// FileName is the config file at the repository root and in the home directory.
const FileName = ".gh-deadhead.yml"

// Protect keeps branches matching Pattern from being deleted.
type Protect struct {
	Pattern string `yaml:"pattern"`
	Comment string `yaml:"comment,omitempty"`
	Source  string `yaml:"-"`
}

// file is the on-disk schema. Pointers tell "unset" from a zero value.
type file struct {
	Base              *string   `yaml:"base"`
	Remote            *string   `yaml:"remote"`
	Confidence        *string   `yaml:"confidence"`
	Fetch             *bool     `yaml:"fetch"`
	Protect           []Protect `yaml:"protect"`
	RespectTowerPins  *bool     `yaml:"respect_tower_pins"`
	Stale             *string   `yaml:"stale"`
	UndoRetentionDays *int      `yaml:"undo_retention_days"`
	Icons             *string   `yaml:"icons"`
	Pager             *bool     `yaml:"pager"`
}

// Settings is the merged result, before command-line flags.
type Settings struct {
	Base, Remote, Confidence, Stale, Icons string
	Fetch, RespectTowerPins, Pager         bool
	UndoRetentionDays                      int
	Protect                                []Protect
}

// Paths locates the files. Empty entries are skipped.
type Paths struct {
	Home string // home directory
	Repo string // top of the current worktree
	// Main is the top of the main worktree, read too so that protections in an
	// untracked file there still apply from a linked worktree.
	Main string
}

// Load merges home, repository and environment, later ones winning for single
// values. Protect lists are combined. A broken or unknown setting is an error:
// silently ignoring a misspelled "protect" would delete what it meant to keep.
func Load(p Paths, getenv func(string) string) (Settings, error) {
	s := Settings{Confidence: "safe", Fetch: true, RespectTowerPins: true, UndoRetentionDays: 90}
	seen := map[string]bool{}
	for _, dir := range []string{p.Home, p.Main, p.Repo} {
		if dir == "" {
			continue
		}
		path := filepath.Join(dir, FileName)
		if seen[path] {
			continue
		}
		seen[path] = true
		f, err := read(path)
		if err != nil {
			return s, fmt.Errorf("%s: %w", path, err)
		}
		if err := s.apply(f, path); err != nil {
			return s, fmt.Errorf("%s: %w", path, err)
		}
	}
	env, err := fromEnv(getenv)
	if err != nil {
		return s, err
	}
	return s, s.apply(env, "environment")
}

func read(path string) (file, error) {
	var f file
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	return parse(b)
}

func parse(b []byte) (file, error) {
	var f file
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return f, err
	}
	return f, nil
}

func (s *Settings) apply(f file, source string) error {
	str := func(dst *string, v *string) {
		if v != nil {
			*dst = *v
		}
	}
	flag := func(dst *bool, v *bool) {
		if v != nil {
			*dst = *v
		}
	}
	str(&s.Base, f.Base)
	str(&s.Remote, f.Remote)
	str(&s.Confidence, f.Confidence)
	str(&s.Stale, f.Stale)
	str(&s.Icons, f.Icons)
	flag(&s.Fetch, f.Fetch)
	flag(&s.RespectTowerPins, f.RespectTowerPins)
	flag(&s.Pager, f.Pager)
	if f.UndoRetentionDays != nil {
		if *f.UndoRetentionDays < 0 {
			return fmt.Errorf("undo_retention_days must not be negative")
		}
		s.UndoRetentionDays = *f.UndoRetentionDays
	}
	for _, pr := range f.Protect {
		if _, err := Glob(pr.Pattern); err != nil {
			return err
		}
		pr.Source = source
		s.Protect = append(s.Protect, pr)
	}
	return nil
}

func fromEnv(getenv func(string) string) (file, error) {
	var f file
	str := func(key string, dst **string) {
		if v := getenv(key); v != "" {
			*dst = &v
		}
	}
	str("GH_DEADHEAD_BASE", &f.Base)
	str("GH_DEADHEAD_REMOTE", &f.Remote)
	str("GH_DEADHEAD_CONFIDENCE", &f.Confidence)
	str("GH_DEADHEAD_STALE", &f.Stale)
	str("GH_DEADHEAD_ICONS", &f.Icons)
	for key, dst := range map[string]**bool{
		"GH_DEADHEAD_FETCH":              &f.Fetch,
		"GH_DEADHEAD_RESPECT_TOWER_PINS": &f.RespectTowerPins,
		"GH_DEADHEAD_PAGER":              &f.Pager,
	} {
		if v := getenv(key); v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return f, fmt.Errorf("%s: want true or false, got %q", key, v)
			}
			*dst = &b
		}
	}
	if v := getenv("GH_DEADHEAD_UNDO_RETENTION_DAYS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return f, fmt.Errorf("GH_DEADHEAD_UNDO_RETENTION_DAYS: want a number, got %q", v)
		}
		f.UndoRetentionDays = &n
	}
	for _, p := range strings.Split(getenv("GH_DEADHEAD_PROTECT"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			f.Protect = append(f.Protect, Protect{Pattern: p})
		}
	}
	return f, nil
}

// Glob compiles a protect pattern. `*` matches any run of characters, slashes
// included, so a pattern protects more rather than less; `?` matches one.
func Glob(pattern string) (*regexp.Regexp, error) {
	if pattern == "" {
		return nil, fmt.Errorf("empty protect pattern")
	}
	var b strings.Builder
	b.WriteString("^")
	r := []rune(pattern)
	for i := 0; i < len(r); i++ {
		switch c := r[i]; c {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		case '[':
			end := i + 1
			for end < len(r) && r[end] != ']' {
				end++
			}
			if end >= len(r) || end == i+1 {
				return nil, fmt.Errorf("bad protect pattern %q: unclosed or empty [...]", pattern)
			}
			class := string(r[i+1 : end])
			neg := ""
			if class[0] == '!' || class[0] == '^' {
				neg, class = "^", class[1:]
			}
			b.WriteString("[" + neg + strings.ReplaceAll(class, `\`, `\\`) + "]")
			i = end
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, fmt.Errorf("bad protect pattern %q: %w", pattern, err)
	}
	return re, nil
}
