package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dbowling/gh-deadhead/internal/gittest"
)

func write(t *testing.T, dir, body string) string {
	t.Helper()
	p := filepath.Join(dir, FileName)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func read1(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestPrecedenceAndCombinedProtect(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	write(t, home, "confidence: risky\nbase: trunk\nfetch: false\nprotect:\n  - pattern: home/*\n")
	write(t, repo, "confidence: behind-remote\nundo_retention_days: 7\nprotect:\n  - pattern: repo/*\n    comment: keep\n")
	s, err := Load(Paths{Home: home, Repo: repo, Main: repo}, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if s.Confidence != "behind-remote" || s.Base != "trunk" || s.Fetch || !s.RespectTowerPins || s.UndoRetentionDays != 7 || len(s.Protect) != 2 {
		t.Fatalf("%+v", s)
	}
	s, err = Load(Paths{Home: home, Repo: repo}, env(map[string]string{
		"GH_DEADHEAD_CONFIDENCE": "safe", "GH_DEADHEAD_FETCH": "true", "GH_DEADHEAD_PROTECT": "a/*, b"}))
	if err != nil || s.Confidence != "safe" || !s.Fetch || len(s.Protect) != 4 {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestBadConfigIsAnError(t *testing.T) {
	for _, body := range []string{"protcet:\n  - pattern: x\n", "protect:\n  - patern: x\n", "protect:\n  - pattern: \"[\"\n", "undo_retention_days: -1\n", ": :"} {
		repo := t.TempDir()
		write(t, repo, body)
		if _, err := Load(Paths{Repo: repo}, env(nil)); err == nil {
			t.Errorf("accepted %q", body)
		}
	}
}

func TestGlob(t *testing.T) {
	for _, c := range []struct {
		pattern, name string
		want          bool
	}{
		{"release/*", "release/1/2", true}, {"release/*", "release", false}, {"feat/?", "feat/a", true},
		{"v[0-9]", "v1", true}, {"v[!0-9]", "v1", false}, {"a.b", "axb", false}, {"*wip*", "x/wip-1", true},
	} {
		re, err := Glob(c.pattern)
		if err != nil || re.MatchString(c.name) != c.want {
			t.Errorf("%s %s: %v", c.pattern, c.name, err)
		}
	}
}

func TestSampleParsesAndInitDoesNotOverwrite(t *testing.T) {
	if _, err := parse([]byte(Sample)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), FileName)
	if err := Init(path, false); err != nil {
		t.Fatal(err)
	}
	if err := Init(path, false); err == nil {
		t.Fatal("overwrote")
	}
	if err := Init(path, true); err != nil {
		t.Fatal(err)
	}
}

func TestAddProtectKeepsComments(t *testing.T) {
	for name, body := range map[string]string{
		"missing": "", "comments only": "# mine\n", "sample": Sample,
		"existing":  "# top\nbase: main # why\nprotect:\n  # first\n  - pattern: a\n",
		"empty key": "protect:\nbase: main\n", "no key": "base: main\n",
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, FileName)
		if body != "" {
			write(t, dir, body)
		}
		for range 2 { // the second call is a no-op
			if err := AddProtect(path, "feat/login", "wip: keep"); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		got := read1(t, path)
		for _, line := range strings.Split(body, "\n") {
			if i := strings.Index(line, "#"); i >= 0 && !strings.Contains(got, line[i:]) {
				t.Errorf("%s lost comment %q in:\n%s", name, line, got)
			}
		}
		s, err := Load(Paths{Repo: dir}, env(nil))
		if err != nil || strings.Count(got, "pattern: feat/login") != 1 || s.Protect[len(s.Protect)-1].Comment != "wip: keep" {
			t.Errorf("%s: %v\n%s", name, err, got)
		}
	}
	dir := t.TempDir()
	path := write(t, dir, "nonsense: 1\n")
	if err := AddProtect(path, "x", ""); err == nil || read1(t, path) != "nonsense: 1\n" {
		t.Fatal("rewrote a file it cannot read")
	}
}

func TestIgnoreAndFileState(t *testing.T) {
	ctx := context.Background()
	for _, local := range []bool{false, true} {
		e := gittest.New(t)
		write(t, e.Dev, "base: main\n")
		if st, err := FileState(ctx, e.Dev); err != nil || st != Untracked {
			t.Fatal(st, err)
		}
		if err := Ignore(ctx, e.Dev, local); err != nil {
			t.Fatal(err)
		}
		if st, _ := FileState(ctx, e.Dev); st != Ignored {
			t.Fatal(st)
		}
		e.Git(e.Dev, "add", "-f", FileName)
		if st, _ := FileState(ctx, e.Dev); st != Tracked {
			t.Fatal(st)
		}
	}
}
