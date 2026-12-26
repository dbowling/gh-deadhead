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
	screenConfirmRemote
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
	m.withRemote = false // opt in again for every batch
	m.status = "preparing" + m.cfg.Glyphs.Ellipsis
	return m.makePlan(names)
}

func (m *Model) makePlan(names []string) tea.Cmd {
	res, ctx, plan, remote, lvl := m.res, m.ctx, m.cfg.Plan, m.withRemote, m.threshold
	return func() tea.Msg { return planMsg(plan(ctx, res, names, remote, lvl)) }
}

func (m *Model) showPlan(p prune.Plan) {
	g := m.cfg.Glyphs
	var out []string
	add := func(s string) { out = append(out, s) }
	add(red.Bold(true).Render(fmt.Sprintf("Delete %d local branch(es)", len(p.Items))))
	for _, it := range p.Items {
		add(fmt.Sprintf("  %s  %s  %s", clean(it.Name), badge(it.Level), dim.Render(clean(it.Proof))))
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
	switch {
	case !m.withRemote:
		add(bold.Render("Remote branches: kept (press r to delete them too)"))
	default:
		add(bold.Render(fmt.Sprintf("Remote branches to delete on %s: %d (confirmed on the next screen)", clean(p.Remotes), len(p.Remote))))
		for _, r := range p.Remote {
			add("  " + clean(r.Branch))
		}
		for _, s := range p.RemoteSkipped {
			add(yellow.Render("  kept " + clean(s.Name) + ": " + clean(s.Reason)))
		}
	}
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
		out = append(out, green.Bold(true).Render(fmt.Sprintf("Deleted %d branch(es)", len(msg.rep.Deleted))))
		for _, e := range msg.rep.Deleted {
			out = append(out, fmt.Sprintf("  %s (was %.8s)", clean(e.Name), e.SHA))
		}
		if len(msg.rep.Failed) > 0 {
			out = append(out, "", red.Render(fmt.Sprintf("Not deleted (%d)", len(msg.rep.Failed))))
			for _, f := range msg.rep.Failed {
				out = append(out, "  "+clean(f.Name)+": "+clean(f.Reason))
			}
		}
		for _, e := range msg.rep.DeletedRemote {
			out = append(out, fmt.Sprintf("  %s/%s (was %.8s)", clean(e.Remote), clean(e.Name), e.SHA))
		}
		for _, f := range msg.rep.FailedRemote {
			out = append(out, red.Render("  remote kept: "+clean(f.Name)+": "+clean(f.Reason)))
		}
		if len(msg.rep.Deleted) > 0 {
			out = append(out, "", "Restore with: "+cyan.Render("gh deadhead undo <branch>"))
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
			if len(m.plan.Items) == 0 {
				return m, nil
			}
			if m.withRemote && len(m.plan.Remote) > 0 {
				m.showRemoteConfirm()
				return m, nil
			}
			return m, m.runDelete()
		case "r":
			if len(m.plan.Items)+len(m.plan.Skipped) == 0 {
				return m, nil // still loading
			}
			m.withRemote = !m.withRemote
			names := []string{}
			for _, it := range m.plan.Items {
				names = append(names, it.Name)
			}
			for _, s := range m.plan.Skipped {
				names = append(names, s.Name)
			}
			m.showText("checking" + m.cfg.Glyphs.Ellipsis)
			m.plan = prune.Plan{} // nothing can be confirmed until it arrives
			return m, m.makePlan(names)
		case "n", "esc", "q":
			m.screen, m.status = screenBrowse, "nothing deleted"
			return m, nil
		case "ctrl+c":
			return m.quit()
		}
	case screenConfirmRemote:
		switch k {
		case "y":
			return m, m.runDelete()
		case "n", "esc", "q":
			m.showPlan(m.plan) // back one step; still nothing deleted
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

func (m *Model) runDelete() tea.Cmd {
	m.screen = screenDeleting
	res, plan, del := m.res, m.plan, m.cfg.Delete
	ctx := context.WithoutCancel(m.ctx)
	return func() tea.Msg {
		rep, err := del(ctx, res, plan)
		return reportMsg{rep, err}
	}
}

func (m *Model) showRemoteConfirm() {
	out := []string{red.Bold(true).Render(fmt.Sprintf("Also delete %d branch(es) on %s", len(m.plan.Remote), clean(m.plan.Remotes))),
		yellow.Render("This affects everyone who uses the repository."), ""}
	for _, r := range m.plan.Remote {
		out = append(out, fmt.Sprintf("  %s  %s  %.8s", clean(r.Branch), badge(r.Level), r.SHA))
		for _, w := range r.Warnings {
			out = append(out, yellow.Render("      "+m.cfg.Glyphs.Warn+" "+clean(w)))
		}
	}
	m.screen = screenConfirmRemote
	m.showText(strings.Join(out, "\n"))
}

func (m *Model) screenLines() []string {
	title, hint := "Confirm", "y delete   r remote branches   n cancel   up/down scroll"
	switch m.screen {
	case screenConfirmRemote:
		title, hint = "Confirm remote deletion", "y delete local and remote   n back"
	case screenDeleting:
		title, hint = "Deleting"+m.cfg.Glyphs.Ellipsis, "please wait"
	case screenReport:
		title, hint = "Done", "enter back to the list   q quit"
	}
	out := []string{bold.Render(title), rule(m.cfg.Glyphs, m.width)}
	out = append(out, pad(strings.Split(m.diff.View(), "\n"), max(m.height-3, 1))...)
	if m.screen != screenDeleting {
		hint = hints(hint)
	}
	return append(out, hint)
}
