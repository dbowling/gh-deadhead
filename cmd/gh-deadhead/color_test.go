package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/prune"
	"github.com/dbowling/gh-deadhead/internal/stash"
)

func TestUseColor(t *testing.T) {
	for _, tc := range []struct {
		name string
		tty  bool
		env  map[string]string
		want bool
	}{
		{"terminal", true, nil, true},
		{"pipe", false, nil, false},
		{"NO_COLOR", true, map[string]string{"NO_COLOR": "1"}, false},
		{"NO_COLOR beats force", true, map[string]string{"NO_COLOR": "1", "CLICOLOR_FORCE": "1"}, false},
		{"forced pipe", false, map[string]string{"CLICOLOR_FORCE": "1"}, true},
		{"force 0", false, map[string]string{"CLICOLOR_FORCE": "0"}, false},
		{"CLICOLOR=0", true, map[string]string{"CLICOLOR": "0"}, false},
		{"dumb", true, map[string]string{"TERM": "dumb"}, false},
	} {
		if got := useColor(tc.tty, func(k string) string { return tc.env[k] }); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Color must only add escape codes: stripped, the text and columns are the same.
func TestColorKeepsText(t *testing.T) {
	res := &engine.Result{BaseRef: "origin/main", Threshold: engine.LevelSafe, Branches: []*engine.Branch{
		{Name: "feat/login", Group: engine.GroupClearly, Level: engine.LevelSafe, Preselected: true, PR: &engine.PRRef{Number: 98, State: "MERGED"}, Reason: "squash"},
		{Name: "fix/x", Group: engine.GroupProbably, Level: engine.LevelRisky, Blockers: []string{"dirty"}, Warnings: []string{"unpushed"}},
		{Name: "wip", Group: engine.GroupNotInMain, Stale: true, Reason: "2 commits not in base"},
	}}
	plan := prune.Plan{Items: []prune.Item{{Name: "feat/login", SHA: "0123456789", Level: engine.LevelSafe, PR: 98, Proof: "squash", Warnings: []string{"w"}}},
		Remotes: "origin", Skipped: []prune.Skip{{Name: "wip", Reason: "blocked"}}}
	render := func() string {
		var b bytes.Buffer
		printList(&b, res)
		printPlan(&b, engine.LevelSafe, plan)
		printStash(&b, stash.Stash{Subject: "wip", Branch: "feat/login", OnBase: true})
		return b.String()
	}
	_ = os.Unsetenv("NO_COLOR")
	t.Setenv("CLICOLOR_FORCE", "")
	plain := render()
	t.Setenv("CLICOLOR_FORCE", "1")
	colored := render()
	if strings.Contains(plain, "\x1b") {
		t.Error("escape codes in piped output")
	}
	if !strings.Contains(colored, "\x1b[32m") {
		t.Error("no color when forced")
	}
	if got := ansi.Strip(colored); got != plain {
		t.Errorf("color changed the text:\n%s\nwant:\n%s", got, plain)
	}
}
