package tui

import (
	"context"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/dbowling/gh-deadhead/internal/config"
	"github.com/dbowling/gh-deadhead/internal/engine"
)

type promptKind int

const (
	promptNone promptKind = iota
	promptComment
	promptIgnore
)

type protectedMsg struct {
	state config.State
	err   error
}

type ignoredMsg struct{ err error }

type pagerMsg struct{ err error }

func (m *Model) startProtect() {
	b := m.current()
	switch {
	case b == nil || m.cfg.Protect == nil:
		m.status = "protecting is not available"
	case b.Protected != "":
		m.status = "already protected: " + clean(b.Protected)
	default:
		m.prompt, m.protect, m.input = promptComment, b.Name, ""
	}
}

func (m *Model) promptKey(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	switch m.prompt {
	case promptComment:
		switch k {
		case "esc":
			m.prompt, m.status = promptNone, "not protected"
		case "enter":
			m.prompt = promptNone
			branch, comment, ctx, protect := m.protect, strings.TrimSpace(m.input), m.ctx, m.cfg.Protect
			return func() tea.Msg {
				st, err := protect(ctx, branch, comment)
				return protectedMsg{st, err}
			}
		case "backspace":
			if r := []rune(m.input); len(r) > 0 {
				m.input = string(r[:len(r)-1])
			}
		default:
			m.input += clean(msg.Text)
		}
	case promptIgnore:
		switch k {
		case "g", "e":
			m.prompt = promptNone
			local, ctx, ignore := k == "e", m.ctx, m.cfg.Ignore
			return func() tea.Msg { return ignoredMsg{ignore(ctx, local)} }
		case "l", "esc":
			m.prompt = promptNone
			return m.reload("protected " + m.protect)
		}
	}
	return nil
}

func (m *Model) afterProtect(msg protectedMsg) tea.Cmd {
	if msg.err != nil {
		m.status = "could not protect: " + clean(msg.err.Error())
		return nil
	}
	switch msg.state {
	case config.Tracked:
		return m.reload("protected; .gh-deadhead.yml is tracked, so it is shared with your team and ignoring it would not apply")
	case config.Untracked:
		if m.cfg.Ignore != nil {
			m.prompt = promptIgnore
			return nil
		}
	}
	return m.reload("protected " + m.protect)
}

func (m *Model) afterIgnore(msg ignoredMsg) tea.Cmd {
	if msg.err != nil {
		return m.reload("protected, but ignoring failed: " + clean(msg.err.Error()))
	}
	return m.reload("protected and ignored")
}

// reload analyzes again so the new protection applies, keeping the selection.
func (m *Model) reload(status string) tea.Cmd {
	m.keep = map[string]bool{}
	for n, on := range m.selected {
		m.keep[n] = on
	}
	m.res, m.quick, m.focus, m.status = nil, nil, focusList, status
	return m.Init()
}

func (m *Model) restoreSelection() {
	if m.keep == nil {
		return
	}
	for _, b := range m.res.Branches {
		if on, ok := m.keep[b.Name]; ok {
			m.selected[b.Name] = on && b.Selectable
		}
	}
	m.keep = nil
}

func (m *Model) openPager(vsBase bool) tea.Cmd {
	b := m.current()
	if b == nil || m.fileCur >= len(b.Files) {
		return nil
	}
	return tea.ExecProcess(m.cfg.Pager(b, b.Files[m.fileCur], vsBase), func(err error) tea.Msg { return pagerMsg{err} })
}

// PagerCommand runs the diff through git, which picks the pager from
// GIT_PAGER, core.pager or PAGER itself.
func PagerCommand(dir string, baseRef func() string) func(*engine.Branch, engine.File, bool) *exec.Cmd {
	return func(b *engine.Branch, f engine.File, vsBase bool) *exec.Cmd {
		from := b.MergeBase
		if vsBase {
			from = baseRef()
		}
		args := []string{"--literal-pathspecs", "--paginate", "diff", "--no-ext-diff", "--no-textconv", "-M", from, b.Tip, "--", f.Path}
		if f.OldPath != "" {
			args = append(args, f.OldPath)
		}
		c := exec.CommandContext(context.Background(), "git", args...)
		c.Dir = dir
		c.Env = os.Environ()
		if os.Getenv("LESS") == "" {
			c.Env = append(c.Env, "LESS=R") // keep short diffs on screen
		}
		return c
	}
}
