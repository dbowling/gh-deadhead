package tui

import (
	"context"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"

	"github.com/dbowling/gh-deadhead/internal/prune"
	"github.com/dbowling/gh-deadhead/internal/stash"
)

func sampleStashes() []stash.Stash {
	files := []stash.File{{Path: "app.txt", Status: "M", Part: stash.Staged}, {Path: "notes.txt", Status: "A", Part: stash.Untracked}}
	return []stash.Stash{
		{Index: 0, SHA: "aaaaaaaaaaaaaaaa", Time: now, Subject: "On feat/login: form \x1b[31mwip", Branch: "feat/login", FileCount: 2, Untracked: true, Files: files},
		{Index: 1, SHA: "bbbbbbbbbbbbbbbb", Time: now, Subject: "autostash", Autostash: true, Files: []stash.File{}},
		{Index: 2, SHA: "cccccccccccccccc", Time: now, Subject: "WIP on fix/old: 123 x", Branch: "fix/old", BranchDeleted: true, InBase: true, Files: []stash.File{}},
	}
}

func stashModel(t *testing.T, dropped *[]string) *StashModel {
	t.Helper()
	m := NewStash(context.Background(), StashConfig{
		Glyphs:   asciiGlyphs,
		Load:     func(context.Context) ([]stash.Stash, error) { return sampleStashes(), nil },
		Annotate: func(_ context.Context, l []stash.Stash) ([]stash.Stash, error) { return l, nil },
		Diff:     func(context.Context, stash.Stash, stash.File) (string, error) { return "+added\n", nil },
		Drop: func(_ context.Context, shas []string) (prune.StashReport, error) {
			*dropped = append(*dropped, shas...)
			return prune.StashReport{Dropped: []prune.Entry{{Name: "stash:aaaa", SHA: shas[0]}}}, nil
		},
	})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 16})
	_, cmd := m.Update(m.Init()())
	m.Update(cmd())
	return m
}

func press(m *StashModel, k string) tea.Cmd {
	msg := tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
	switch k {
	case "esc":
		msg = tea.KeyPressMsg{Code: tea.KeyEscape}
	case "enter":
		msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	case "space":
		msg = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	}
	_, cmd := m.Update(msg)
	return cmd
}

func shot(m *StashModel) []byte { return []byte(ansi.Strip(m.View().Content) + "\n") }

func TestStashList(t *testing.T) {
	var dropped []string
	golden.RequireEqual(t, shot(stashModel(t, &dropped)))
}

func TestStashFilesAndDiff(t *testing.T) {
	var dropped []string
	m := stashModel(t, &dropped)
	press(m, "enter")
	m.Update(press(m, "enter")())
	golden.RequireEqual(t, shot(m))
}

func TestStashDropNeedsSelectionAndConfirmation(t *testing.T) {
	var dropped []string
	m := stashModel(t, &dropped)
	press(m, "d")
	if m.mode != stashList || len(m.selected) != 0 {
		t.Fatal("nothing may be preselected")
	}
	press(m, "space")
	press(m, "d")
	golden.RequireEqual(t, shot(m))
	press(m, "n")
	press(m, "d")
	cmd := press(m, "y")
	if press(m, "q") != nil {
		t.Fatal("quit during a drop")
	}
	m.Update(cmd())
	if len(dropped) != 1 || dropped[0] != "aaaaaaaaaaaaaaaa" || m.mode != stashReport {
		t.Fatal(dropped, m.mode)
	}
	if cmd := press(m, "enter"); cmd == nil || len(m.selected) != 0 {
		t.Fatal("should reload with nothing selected")
	}
}

func TestStashSortAndGroup(t *testing.T) {
	var dropped []string
	m := stashModel(t, &dropped)
	press(m, "s")
	if m.list[0].Branch != "feat/login" || m.list[2].Branch != "" {
		t.Fatalf("%+v", m.list)
	}
	press(m, "g")
	golden.RequireEqual(t, shot(m))
}
