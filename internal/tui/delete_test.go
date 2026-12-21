package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/prune"
)

// deleting builds a model directly and feeds it messages, which keeps the
// confirm/delete/report states deterministic.
func deleting(t *testing.T, calls *[]prune.Plan) *Model {
	t.Helper()
	m := New(context.Background(), Config{
		Glyphs: asciiGlyphs, Now: func() time.Time { return now },
		Load: func(context.Context, func([]engine.Branch)) (*engine.Result, error) { return sample(), nil },
		Plan: func(_ context.Context, _ *engine.Result, names []string, remote bool, _ engine.Level) prune.Plan {
			p := prune.Plan{
				Items:   []prune.Item{{Name: names[0], Level: engine.LevelSafe, Proof: "squash-merged in PR #98", Worktree: "/tmp/wt", Ignored: 2}},
				Skipped: []prune.Skip{{Name: "fix/dirty-tree", Reason: "dirty worktree"}},
			}
			if remote {
				p.Remotes = "origin"
				p.Remote = []prune.RemoteItem{{Local: names[0], Branch: names[0], SHA: "0123456789abcdef", Level: engine.LevelSafe}}
			}
			return p
		},
		Delete: func(_ context.Context, _ *engine.Result, p prune.Plan) (prune.Report, error) {
			*calls = append(*calls, p)
			return prune.Report{Deleted: []prune.Entry{{Name: "feat/login", SHA: "0123456789abcdef"}}}, nil
		},
	})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	m.Update(doneMsg{res: sample()})
	return m
}

func key(m *Model, k string) tea.Cmd {
	msg := tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
	switch k {
	case "esc":
		msg = tea.KeyPressMsg{Code: tea.KeyEscape}
	case "enter":
		msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	case "ctrl+c":
		msg = tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	}
	_, cmd := m.Update(msg)
	return cmd
}

func TestConfirmAndDelete(t *testing.T) {
	var calls []prune.Plan
	m := deleting(t, &calls)
	m.Update(key(m, "d")())
	golden.RequireEqual(t, screen(m))

	cmd := key(m, "y")
	// While deleting, nothing interrupts, not even ctrl+c.
	if c := key(m, "ctrl+c"); c != nil || m.screen != screenDeleting {
		t.Fatal("deletion can be interrupted")
	}
	m.Update(cmd())
	if len(calls) != 1 || !strings.Contains(ansi.Strip(m.View().Content), "Deleted 1 branch(es)") {
		t.Fatalf("%d calls\n%s", len(calls), screen(m))
	}
	// Going back reloads the list.
	reload := key(m, "enter")
	if m.screen != screenBrowse || m.res != nil || reload == nil {
		t.Fatal("did not reload")
	}
}

func TestCancelDeletesNothing(t *testing.T) {
	for _, k := range []string{"n", "esc", "q"} {
		var calls []prune.Plan
		m := deleting(t, &calls)
		m.Update(key(m, "d")())
		if cmd := key(m, k); cmd != nil || m.screen != screenBrowse || len(calls) != 0 {
			t.Fatalf("%s: screen %v calls %d", k, m.screen, len(calls))
		}
	}
}

func TestEnterDoesNotConfirm(t *testing.T) {
	var calls []prune.Plan
	m := deleting(t, &calls)
	m.Update(key(m, "d")())
	key(m, "enter")
	if m.screen != screenConfirm || len(calls) != 0 {
		t.Fatal("enter must not delete")
	}
}

func TestDeleteWithNothingSelected(t *testing.T) {
	h := start(t, asciiGlyphs)
	h.press("a", "d")
	m := h.finish()
	if m.screen != screenBrowse {
		t.Fatal(m.screen)
	}
}

func TestRemoteNeedsOptInAndItsOwnConfirmation(t *testing.T) {
	var calls []prune.Plan
	m := deleting(t, &calls)
	m.Update(key(m, "d")())
	cmd := key(m, "r")
	if key(m, "y") != nil {
		t.Fatal("confirmed while the plan was still loading")
	}
	m.Update(cmd())
	if key(m, "y") != nil || m.screen != screenConfirmRemote {
		t.Fatal("remote deletion needs a second confirmation")
	}
	golden.RequireEqual(t, screen(m))
	key(m, "n")
	if m.screen != screenConfirm || len(calls) != 0 {
		t.Fatal("n should go back without deleting")
	}
	key(m, "y")
	m.Update(key(m, "y")())
	if len(calls) != 1 || len(calls[0].Remote) != 1 {
		t.Fatalf("%+v", calls)
	}
}

func TestRemoteOptInResetsPerBatch(t *testing.T) {
	var calls []prune.Plan
	m := deleting(t, &calls)
	m.Update(key(m, "d")())
	m.Update(key(m, "r")())
	key(m, "n")
	m.Update(key(m, "d")())
	if m.withRemote || len(m.plan.Remote) != 0 {
		t.Fatal("remote opt-in leaked into the next batch")
	}
}
