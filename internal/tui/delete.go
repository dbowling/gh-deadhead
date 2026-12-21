package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/dbowling/gh-deadhead/internal/prune"
)

type screenKind int

const (
	screenBrowse screenKind = iota
	screenConfirm
	screenDeleting
	screenReport
)

type planMsg prune.Plan

type reportMsg struct {
	rep prune.Report
	err error
}

func (m *Model) startDelete() tea.Cmd {
	if m.cfg.Plan == nil || m.cfg.Delete == nil {
		m.status = "deleting is not available"
		return nil
	}
	names := m.Selected()
	if len(names) == 0 {
		m.status = "nothing selected"
		return nil
	}
	res, ctx, plan := m.res, m.ctx, m.cfg.Plan
	m.status = "preparing" + m.cfg.Glyphs.Ellipsis
	return func() tea.Msg { return planMsg(plan(ctx, res, names)) }
}

func (m *Model) showPlan(p prune.Plan) {
	g := m.cfg.Glyphs
	var out []string
	add := func(s string) { out = append(out, s) }
	add(bold.Render(fmt.Sprintf("Delete %d local branch(es)", len(p.Items))))
	for _, it := range p.Items {
		add(fmt.Sprintf("  %s  %s  %s", clean(it.Name), badge(it.Level), clean(it.Proof)))
		for _, w := range it.Warnings {
			add(yellow.Render("      " + g.Warn + " " + clean(w)))
		}
	}
	if wts := p.Worktrees(); len(wts) > 0 {
		add("")
		add(bold.Render(fmt.Sprintf("Remove %d worktree(s)", len(wts))))
		for _, it := range wts {
			add(fmt.Sprintf("  %s  (%s)", clean(it.Worktree), clean(it.Name)))
			if it.Ignored > 0 {
				add(red.Render(fmt.Sprintf("      %s also deletes %d ignored file(s) or folder(s); undo cannot restore them", g.Warn, it.Ignored)))
			}
		}
	}
	add("")
	add(bold.Render("Remote branches: none will be touched"))
	if len(p.Skipped) > 0 {
		add("")
		add(bold.Render(fmt.Sprintf("Skipped (%d)", len(p.Skipped))))
		for _, s := range p.Skipped {
			add("  " + clean(s.Name) + ": " + clean(s.Reason))
		}
	}
	m.plan = p
	m.screen, m.status = screenConfirm, ""
	m.showText(strings.Join(out, "\n"))
}

func (m *Model) showReport(msg reportMsg) {
	var out []string
	if msg.err != nil {
		out = append(out, red.Render("Nothing was deleted: "+clean(msg.err.Error())))
	} else {
		out = append(out, bold.Render(fmt.Sprintf("Deleted %d branch(es)", len(msg.rep.Deleted))))
		for _, e := range msg.rep.Deleted {
			out = append(out, fmt.Sprintf("  %s (was %.8s)", clean(e.Name), e.SHA))
		}
		if len(msg.rep.Failed) > 0 {
			out = append(out, "", red.Render(fmt.Sprintf("Not deleted (%d)", len(msg.rep.Failed))))
			for _, f := range msg.rep.Failed {
				out = append(out, "  "+clean(f.Name)+": "+clean(f.Reason))
			}
		}
		if len(msg.rep.Deleted) > 0 {
			out = append(out, "", "Restore with: gh deadhead undo <branch>")
		}
	}
	m.screen = screenReport
	m.showText(strings.Join(out, "\n"))
}

func (m *Model) showText(s string) {
	m.sizeDiff()
	m.diff.SetContent(s)
	m.diff.GotoTop()
}

// screenKey handles keys on the confirm, deleting and report screens.
func (m *Model) screenKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	switch m.screen {
	case screenDeleting:
		return m, nil // never interrupt a deletion, not even with ctrl+c
	case screenConfirm:
		switch k {
		case "y":
			m.screen = screenDeleting
			res, plan, del := m.res, m.plan, m.cfg.Delete
			ctx := context.WithoutCancel(m.ctx)
			return m, func() tea.Msg {
				rep, err := del(ctx, res, plan)
				return reportMsg{rep, err}
			}
		case "n", "esc", "q":
			m.screen, m.status = screenBrowse, "nothing deleted"
			return m, nil
		case "ctrl+c":
			return m.quit()
		}
	case screenReport:
		switch k {
		case "q", "ctrl+c":
			return m.quit()
		case "enter", "esc":
			// Analyze again: the branch list has changed.
			m.screen, m.res, m.quick, m.focus = screenBrowse, nil, nil, focusList
			m.cursor = [3]int{}
			return m, m.Init()
		}
	}
	var cmd tea.Cmd
	m.diff, cmd = m.diff.Update(msg)
	return m, cmd
}

func (m *Model) screenLines() []string {
	title, hint := "Confirm", "y delete   n cancel   up/down scroll"
	switch m.screen {
	case screenDeleting:
		title, hint = "Deleting"+m.cfg.Glyphs.Ellipsis, "please wait"
	case screenReport:
		title, hint = "Done", "enter back to the list   q quit"
	}
	out := []string{bold.Render(title), strings.Repeat(m.cfg.Glyphs.Rule, m.width)}
	out = append(out, pad(strings.Split(m.diff.View(), "\n"), max(m.height-3, 1))...)
	return append(out, hint)
}
