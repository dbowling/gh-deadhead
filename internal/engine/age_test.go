package engine

import (
	"testing"
	"time"

	"github.com/dbowling/gh-deadhead/internal/gittest"
)

func TestParseStale(t *testing.T) {
	day := 24 * time.Hour
	for in, want := range map[string]time.Duration{"": 0, "90d": 90 * day, "2w": 14 * day, "3mo": 90 * day, "1y": 365 * day, "12h": 12 * time.Hour} {
		if got, err := ParseStale(in); err != nil || got != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"90", "d", "-1d", "0d", "3m", "9999999d"} {
		if _, err := ParseStale(in); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
}

func TestStaleIsOnlyForUnmergedAndNeverSelected(t *testing.T) {
	e := gittest.New(t)
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-02T00:00:00Z")
	e.Git(e.Dev, "checkout", "-q", "-b", "old/unmerged")
	e.Write(e.Dev, "new.txt", "x\n")
	e.Commit(e.Dev, "old work")
	e.Git(e.Dev, "checkout", "-q", "main")
	e.Git(e.Dev, "branch", "old/merged")
	res, err := Analyze(t.Context(), Options{Dir: e.Dev, Stale: 90 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, b := range res.Branches {
		switch b.Name {
		case "old/unmerged":
			seen++
			if !b.Stale || b.Preselected || b.Group != GroupNotInMain {
				t.Fatalf("%+v", b)
			}
		case "old/merged", "main":
			if b.Stale {
				t.Fatalf("merged or base marked stale: %+v", b)
			}
		}
	}
	if seen != 1 {
		t.Fatal("branch missing")
	}
}
