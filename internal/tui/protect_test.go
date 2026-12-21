package tui

import (
	"context"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/exp/golden"

	"github.com/dbowling/gh-deadhead/internal/config"
	"github.com/dbowling/gh-deadhead/internal/prune"
)

func TestProtectAsksForCommentThenIgnore(t *testing.T) {
	var calls []prune.Plan
	m := deleting(t, &calls)
	var branch, comment string
	var local, ignored bool
	m.cfg.Protect = func(_ context.Context, b, c string) (config.State, error) {
		branch, comment = b, c
		return config.Untracked, nil
	}
	m.cfg.Ignore = func(_ context.Context, l bool) error { local, ignored = l, true; return nil }
	key(m, "p")
	for _, r := range "why" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	golden.RequireEqual(t, screen(m))
	m.Update(key(m, "enter")())
	if branch == "" || comment != "why" || m.prompt != promptIgnore {
		t.Fatal(branch, comment, m.prompt)
	}
	cmd := key(m, "e")
	m.Update(cmd())
	if !ignored || !local || m.res != nil {
		t.Fatal("should ignore locally and reload")
	}
}

func TestProtectTrackedFileDoesNotOfferIgnore(t *testing.T) {
	var calls []prune.Plan
	m := deleting(t, &calls)
	m.cfg.Protect = func(context.Context, string, string) (config.State, error) { return config.Tracked, nil }
	key(m, "p")
	m.Update(key(m, "enter")())
	if m.prompt != promptNone || m.res != nil {
		t.Fatal("tracked file: no ignore offer, just reload")
	}
}
