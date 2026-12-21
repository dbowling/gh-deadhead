package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"
	"github.com/charmbracelet/x/exp/teatest/v2"

	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/gittest"
)

var now = time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

func days(n int) time.Time { return now.Add(-time.Duration(n) * 24 * time.Hour) }

func sample() *engine.Result {
	merged := days(3)
	pr := engine.PRRef{Number: 98, State: "MERGED", Title: "Add login", URL: "https://example.test/pull/98", Base: "main", MergedAt: &merged, Selected: true}
	br := func(name string, g engine.Group, l engine.Level, age int) *engine.Branch {
		b := &engine.Branch{Name: name, Group: g, Level: l, LastCommit: days(age), Selectable: g != engine.GroupNotInMain}
		if l > engine.LevelNone {
			b.Evidence = []engine.Evidence{{Level: l, Detail: "proof for " + name}}
		} else {
			b.Reason = "pushed, no PR"
		}
		return b
	}
	login := br("feat/login", engine.GroupClearly, engine.LevelSafe, 4)
	login.PR = &pr
	login.Behind = 7
	login.Evidence[0].Detail = "squash-merged in PR #98"
	login.Files = []engine.File{
		{Path: "auth/login.go", Status: "A", Marker: "="},
		{Path: "auth/session.go", Status: "M", Marker: "~"},
		{Path: "auth/token.go", OldPath: "auth/old.go", Status: "R", Marker: "!"},
	}
	blocked := br("fix/dirty-tree", engine.GroupClearly, engine.LevelSafe, 40)
	blocked.Blockers = []string{"checked out in worktree /tmp/wt with 3 uncommitted or untracked changes"}
	blocked.Selectable = false
	return &engine.Result{Remote: "origin", Base: "main", BaseRef: "origin/main", Threshold: engine.LevelSafe, Branches: []*engine.Branch{
		login, blocked,
		br("chore/behind", engine.GroupProbably, engine.LevelBehindRemote, 10),
		br("spike/force-pushed", engine.GroupProbably, engine.LevelRisky, 200),
		br("wip/idea", engine.GroupNotInMain, engine.LevelNone, 1),
	}}
}

type harness struct {
	t      *testing.T
	tm     *teatest.TestModel
	opened []string
	diffs  chan bool
}

func start(t *testing.T, g Glyphs) *harness {
	t.Helper()
	h := &harness{t: t, diffs: make(chan bool, 8)}
	m := New(context.Background(), Config{
		Glyphs: g, Now: func() time.Time { return now },
		Load: func(context.Context, func([]engine.Branch)) (*engine.Result, error) { return sample(), nil },
		Open: func(u string) error { h.opened = append(h.opened, u); return nil },
		Diff: func(_ context.Context, _ *engine.Branch, f engine.File, vsBase bool) (string, error) {
			h.diffs <- vsBase
			return "diff --git a/" + f.Path + " b/" + f.Path + "\n--- a\n+++ b\n@@ -1 +1 @@\n-old\n+new \x1b]0;evil\x07line\n", nil
		},
	})
	h.tm = teatest.NewTestModel(t, m, teatest.WithInitialTermSize(120, 24))
	h.waitFor("Clearly merged (2)")
	return h
}

func (h *harness) waitFor(s string) {
	h.t.Helper()
	teatest.WaitFor(h.t, h.tm.Output(), func(b []byte) bool { return strings.Contains(ansi.Strip(string(b)), s) },
		teatest.WithDuration(5*time.Second))
}

func (h *harness) press(keys ...string) {
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "tab":
			msg = tea.KeyPressMsg{Code: tea.KeyTab}
		case "space":
			msg = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
		default:
			msg = tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
		}
		h.tm.Send(msg)
	}
}

// nextDiff waits for the next diff request and reports its "vs base" flag.
func (h *harness) nextDiff() bool {
	h.t.Helper()
	select {
	case v := <-h.diffs:
		return v
	case <-time.After(5 * time.Second):
		h.t.Fatal("no diff requested")
		return false
	}
}

// finish quits (from the list) and returns the final model.
func (h *harness) finish() *Model {
	h.t.Helper()
	h.tm.Send(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	return h.tm.FinalModel(h.t, teatest.WithFinalTimeout(5*time.Second)).(*Model)
}

func screen(m *Model) []byte { return []byte(ansi.Strip(m.View().Content) + "\n") }

func TestSnapshotListASCII(t *testing.T) {
	m := start(t, asciiGlyphs).finish()
	golden.RequireEqual(t, screen(m))
	for _, r := range string(screen(m)) {
		if r > 127 {
			t.Fatalf("non-ASCII rune %q in ASCII mode", r)
		}
	}
	if got := strings.Join(m.Selected(), ","); got != "feat/login" {
		t.Fatalf("preselected %q", got)
	}
}

func TestSnapshotListUnicode(t *testing.T) {
	golden.RequireEqual(t, screen(start(t, unicodeGlyphs).finish()))
}

func TestSnapshotPicker(t *testing.T) {
	h := start(t, asciiGlyphs)
	h.press("c", "j")
	golden.RequireEqual(t, screen(h.finish()))
}

func TestPickerChangesSelection(t *testing.T) {
	h := start(t, asciiGlyphs)
	h.press("c", "j", "j", "enter")
	m := h.finish()
	if got := strings.Join(m.Selected(), ","); got != "chore/behind,feat/login,spike/force-pushed" {
		t.Fatalf("selected %q", got)
	}
}

func TestSelectionRules(t *testing.T) {
	h := start(t, asciiGlyphs)
	h.press("j", "space")               // the blocked branch
	h.press("tab", "tab", "space", "a") // not-in-main, then clear all
	m := h.finish()
	if len(m.Selected()) != 0 {
		t.Fatalf("selected %v", m.Selected())
	}
}

func TestSnapshotFilesAndDiff(t *testing.T) {
	h := start(t, asciiGlyphs)
	h.press("enter", "j", "j", "enter")
	h.waitFor("+new")
	m := h.finish()
	golden.RequireEqual(t, screen(m))
	if strings.Contains(m.View().Content, "\x1b]0") {
		t.Fatal("escape sequence from file content reached the screen")
	}
}

func TestDiffToggleAndOpen(t *testing.T) {
	h := start(t, asciiGlyphs)
	h.press("o", "enter", "enter")
	first := h.nextDiff()
	h.press("b")
	second := h.nextDiff()
	h.press("esc", "esc")
	m := h.finish()
	if m.focus != focusList || !first || second {
		t.Fatalf("focus %v, vs base %v then %v", m.focus, first, second)
	}
	if len(h.opened) != 1 || h.opened[0] != "https://example.test/pull/98" {
		t.Fatalf("opened %v", h.opened)
	}
}

func TestFilterAndSort(t *testing.T) {
	h := start(t, asciiGlyphs)
	h.press("tab", "s", "s") // age, oldest first
	m := h.finish()
	if r := m.rows(); r[0].Name != "spike/force-pushed" {
		t.Fatalf("age sort: %s", r[0].Name)
	}
	h = start(t, asciiGlyphs)
	h.press("/", "d", "i", "r", "t", "enter")
	m = h.finish()
	if r := m.rows(); len(r) != 1 || r[0].Name != "fix/dirty-tree" {
		t.Fatalf("filter: %d rows", len(r))
	}
}

func TestLoadError(t *testing.T) {
	m := New(context.Background(), Config{Glyphs: asciiGlyphs,
		Load: func(context.Context, func([]engine.Branch)) (*engine.Result, error) { return nil, errors.New("boom") }})
	tm := teatest.NewTestModel(t, m, teatest.WithInitialTermSize(60, 10))
	teatest.WaitFor(t, tm.Output(), func(b []byte) bool { return strings.Contains(string(b), "boom") })
	tm.Send(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if tm.FinalModel(t, teatest.WithFinalTimeout(5*time.Second)).(*Model).Err() == nil {
		t.Fatal("want error")
	}
}

func TestSmallTerminalFits(t *testing.T) {
	m := start(t, asciiGlyphs).finish()
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 8})
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	if len(lines) > 8 {
		t.Fatalf("%d lines", len(lines))
	}
	for _, l := range lines {
		if ansi.StringWidth(l) > 40 {
			t.Fatalf("too wide: %q", l)
		}
	}
}

func TestResolveGlyphs(t *testing.T) {
	env := func(vars map[string]string, nerd bool) Env {
		return Env{Getenv: func(k string) string { return vars[k] }, HasNerdFont: func() bool { return nerd }}
	}
	utf := map[string]string{"LANG": "en_US.UTF-8", "TERM": "xterm"}
	cases := []struct {
		setting string
		env     Env
		want    string
	}{
		{"", env(utf, true), "nerd"},
		{"", env(utf, false), "unicode"},
		{"", env(map[string]string{"LANG": "C"}, true), "ascii"},
		{"", env(map[string]string{"LANG": "en_US.UTF-8", "TERM": "dumb"}, true), "ascii"},
		{"", env(map[string]string{"LC_ALL": "C", "LANG": "en_US.UTF-8"}, true), "ascii"},
		{"", env(map[string]string{"GH_DEADHEAD_ICONS": "unicode"}, true), "unicode"},
		{"ascii", env(utf, true), "ascii"},
		{"nerd", env(map[string]string{"LANG": "C"}, false), "nerd"},
	}
	for i, c := range cases {
		g, err := ResolveGlyphs(c.setting, c.env)
		if err != nil || g.Name != c.want {
			t.Errorf("case %d: %s %v, want %s", i, g.Name, err, c.want)
		}
	}
	if _, err := ResolveGlyphs("emoji", env(utf, false)); err == nil {
		t.Error("want error")
	}
	if !isNerdName("FiraCodeNerdFont-Regular.ttf") || !isNerdName("Meslo LG M for Powerline") || isNerdName("Helvetica") {
		t.Error("font name matching")
	}
}

func TestClean(t *testing.T) {
	if got := clean("a\x1b[31mb\tc\u202ed"); got != "a[31mb    cd" {
		t.Fatalf("%q", got)
	}
}

func TestGitDiffModes(t *testing.T) {
	e := gittest.New(t)
	e.PushBranch("feat/d", func() { e.Replace(e.Dev, 3, "branch side") })
	e.HubCommit(func() { e.Replace(e.Hub, 15, "base side") }, "base moves")
	res, err := engine.Analyze(context.Background(), engine.Options{Dir: e.Dev})
	if err != nil {
		t.Fatal(err)
	}
	diff := GitDiff(e.Dev, func() string { return res.BaseSHA })
	for _, b := range res.Branches {
		if b.Name != "feat/d" {
			continue
		}
		vsBase, err1 := diff(context.Background(), b, b.Files[0], true)
		vsMB, err2 := diff(context.Background(), b, b.Files[0], false)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		if !strings.Contains(vsBase, "-base side") || strings.Contains(vsMB, "base side") {
			t.Fatalf("vs base:\n%s\nvs merge-base:\n%s", vsBase, vsMB)
		}
		return
	}
	t.Fatal("branch missing")
}
