package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dbowling/gh-deadhead/internal/config"
)

func TestProtectAndPinsStopPrune(t *testing.T) {
	cases := map[string]func(t *testing.T, repo string) []string{
		"flag": func(*testing.T, string) []string { return []string{"--protect", "feat/*"} },
		"env": func(t *testing.T, _ string) []string {
			t.Setenv("GH_DEADHEAD_PROTECT", "feat/a")
			return nil
		},
		"repo file": func(t *testing.T, repo string) []string {
			if err := config.AddProtect(filepath.Join(repo, config.FileName), "feat/a", ""); err != nil {
				t.Fatal(err)
			}
			return nil
		},
		"pin": nil,
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			e := merged(t)
			var extra []string
			if setup == nil {
				e.Git(e.Dev, "config", "branch.feat/a.gtpinned", "true")
			} else {
				extra = setup(t, e.Dev)
			}
			code, out, errs := exec(append([]string{"prune", "--yes", "--no-github", "-C", e.Dev}, extra...)...)
			if code != exitOK || !hasBranch(e) || !strings.Contains(out, "protected") {
				t.Fatalf("%d %s %s", code, out, errs)
			}
		})
	}
}

func TestPinsCanBeIgnored(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GH_DEADHEAD_RESPECT_TOWER_PINS", "false")
	e := merged(t)
	e.Git(e.Dev, "config", "branch.feat/a.gtpinned", "true")
	if code, out, errs := exec("prune", "--yes", "--no-github", "-C", e.Dev); code != exitOK || hasBranch(e) {
		t.Fatalf("%d %s %s", code, out, errs)
	}
}

func TestBadConfigDeletesNothing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, body := range []string{"protcet: []\n", "base: \"--upload-pack=x\"\n"} {
		e := merged(t)
		if err := os.WriteFile(filepath.Join(e.Dev, config.FileName), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if code, _, _ := exec("prune", "--yes", "--no-github", "-C", e.Dev); code == exitOK || !hasBranch(e) {
			t.Fatalf("%q: %d", body, code)
		}
	}
}

func TestConfigInit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	e := merged(t)
	if code, out, _ := exec("config", "init", "--stdout", "-C", e.Dev); code != exitOK || out != config.Sample {
		t.Fatal(code)
	}
	for _, args := range [][]string{{"config", "init", "-C", e.Dev}, {"config", "init", "--global", "-C", e.Dev}} {
		if code, _, errs := exec(args...); code != exitOK {
			t.Fatalf("%v: %s", args, errs)
		}
		if code, _, _ := exec(args...); code != exitError {
			t.Fatal("overwrote without --force")
		}
		if code, _, _ := exec(append(args, "--force")...); code != exitOK {
			t.Fatal("--force")
		}
	}
	if _, err := os.Stat(filepath.Join(home, config.FileName)); err != nil {
		t.Fatal(err)
	}
}

func TestListStale(t *testing.T) {
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-02T00:00:00Z")
	e := merged(t)
	e.Git(e.Dev, "checkout", "-q", "-b", "old/unmerged")
	e.Write(e.Dev, "new.txt", "x\n")
	e.Commit(e.Dev, "old work")
	args := func(a ...string) []string { return append([]string{"list", "--no-github", "-C", e.Dev}, a...) }
	code, out, errs := exec(args("--stale", "90d", "--stale-only", "--sort", "age")...)
	if code != exitOK || !strings.Contains(out, "old/unmerged") || !strings.Contains(out, "stale:") || strings.Contains(out, "feat/a") {
		t.Fatalf("%d %s %s", code, out, errs)
	}
	for _, a := range [][]string{{"--stale-only"}, {"--stale", "soon"}, {"--sort", "size"}} {
		if code, _, _ := exec(args(a...)...); code != exitUsage {
			t.Fatalf("%v: %d", a, code)
		}
	}
}
