package tui

import (
	"testing"

	"github.com/charmbracelet/x/exp/golden"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/prune"
)

func TestStaleFilterAndHighlight(t *testing.T) {
	var calls []prune.Plan
	m := deleting(t, &calls)
	key(m, "t")
	if m.staleOnly {
		t.Fatal("nothing is stale yet")
	}
	for _, b := range m.res.Branches {
		if b.Group == engine.GroupNotInMain && len(b.Blockers) == 0 {
			b.Stale = true
			break
		}
	}
	before := len(m.Selected())
	key(m, "t")
	if !m.staleOnly || len(m.rows()) != 1 || len(m.Selected()) != before {
		t.Fatal(m.staleOnly, len(m.rows()))
	}
	golden.RequireEqual(t, screen(m))
	key(m, "t")
	if m.staleOnly {
		t.Fatal("toggle off")
	}
}
