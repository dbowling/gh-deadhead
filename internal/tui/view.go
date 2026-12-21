package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/dbowling/gh-deadhead/internal/engine"
)

var (
	bold    = lipgloss.NewStyle().Bold(true)
	dim     = lipgloss.NewStyle().Faint(true)
	reverse = lipgloss.NewStyle().Reverse(true)
	green   = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	yellow  = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	red     = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	cyan    = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	alarm   = lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true).Reverse(true)
)

// View implements tea.Model.
func (m *Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.WindowTitle = "gh deadhead"
	return v
}

func (m *Model) render() string {
	w, h := m.width, m.height
	if w == 0 || h == 0 {
		return ""
	}
	g := m.cfg.Glyphs
	var lines []string
	switch {
	case m.loadErr != nil:
		lines = []string{"error: " + clean(m.loadErr.Error()), "", "q to quit"}
	case m.res == nil:
		lines = m.loadingLines()
	case m.screen != screenBrowse:
		lines = m.screenLines()
	case m.focus == focusDiff:
		lines = m.diffLines()
	default:
		lines = []string{m.header(), m.tabs(), strings.Repeat(g.Rule, w)}
		body := h - 5
		switch {
		case m.help:
			lines = append(lines, helpLines(body)...)
		case m.picker:
			lines = append(lines, m.pickerLines(body)...)
		default:
			left := max(w*11/20, 20)
			l, r := m.listLines(left, body), m.detailLines(w-left-3, body)
			for i := 0; i < body; i++ {
				lines = append(lines, fit(l[i], left, g.Ellipsis)+" "+g.Sep+" "+r[i])
			}
		}
		lines = append(lines, strings.Repeat(g.Rule, w), m.footer())
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	for i := range lines {
		lines[i] = strings.TrimRight(fit(lines[i], w, g.Ellipsis), " ")
	}
	return strings.Join(lines, "\n")
}

func (m *Model) loadingLines() []string {
	g := m.cfg.Glyphs
	if m.quick == nil {
		return []string{"reading the repository" + g.Ellipsis}
	}
	out := []string{fmt.Sprintf("checking %d branches%s", len(m.quick), g.Ellipsis), ""}
	for _, b := range m.quick {
		out = append(out, fmt.Sprintf("  %s  %s", clean(b.Name), dim.Render(relAge(m.cfg.Now(), b.LastCommit))))
	}
	return out
}

func (m *Model) header() string {
	s := fmt.Sprintf("%s  base %s   threshold %s   sort %s   %d selected",
		bold.Render("gh deadhead"), clean(m.res.BaseRef), m.threshold, sortNames[m.sortMode], len(m.Selected()))
	if len(m.res.Warnings) > 0 {
		s += "   " + yellow.Render(m.cfg.Glyphs.Warn+" "+clean(m.res.Warnings[0]))
	}
	return s
}

func (m *Model) tabs() string {
	var parts []string
	for i, title := range tabTitles {
		n := 0
		for _, b := range m.res.Branches {
			if b.Group == tabGroups[i] {
				n++
			}
		}
		label := fmt.Sprintf(" %d %s (%d) ", i+1, title, n)
		if i == m.tab {
			label = reverse.Render(label)
		}
		parts = append(parts, label)
	}
	return strings.Join(parts, " ")
}

func badge(l engine.Level) string {
	switch l {
	case engine.LevelSafe:
		return green.Render("SAFE  ")
	case engine.LevelBehindRemote:
		return yellow.Render("BEHIND")
	case engine.LevelRisky:
		return red.Render("RISKY ")
	}
	return dim.Render("      ")
}

// window returns the first visible index so cur stays on screen.
func window(cur, total, height int) int {
	if cur < height || height <= 0 {
		return 0
	}
	return min(cur-height+1, max(total-height, 0))
}

func pad(lines []string, n int) []string {
	for len(lines) < n {
		lines = append(lines, "")
	}
	return lines[:max(n, 0)]
}

func (m *Model) listLines(width, height int) []string {
	g := m.cfg.Glyphs
	rows := m.rows()
	cur := 0
	if m.current() != nil {
		cur = m.cursor[m.tab]
	}
	var out []string
	if len(rows) == 0 {
		out = append(out, dim.Render("  nothing here"))
	}
	for i := window(cur, len(rows), height); i < len(rows) && len(out) < height; i++ {
		b := rows[i]
		mark := strings.Repeat(" ", lipgloss.Width(g.Cursor))
		if i == cur {
			mark = g.Cursor
		}
		box := g.Unchecked
		switch {
		case len(b.Blockers) > 0:
			box = g.Blocked
		case !b.Selectable:
			box = strings.Repeat(" ", lipgloss.Width(g.Unchecked))
		case m.selected[b.Name]:
			box = g.Checked
		}
		pr := ""
		if b.PR != nil {
			pr = fmt.Sprintf("#%d", b.PR.Number)
		}
		age := fmt.Sprintf("%4s", relAge(m.cfg.Now(), b.LastCommit))
		if m.anyStale() {
			if b.Stale {
				age = yellow.Render(age + "*")
			} else {
				age += " "
			}
		}
		tail := fmt.Sprintf(" %-6s %s %s", pr, badge(b.Level), age)
		nameW := width - lipgloss.Width(mark) - lipgloss.Width(box) - lipgloss.Width(tail) - 2
		label := clean(b.Name)
		if b.Pinned {
			label = g.Pin + " " + label
		}
		name := fit(label, nameW, g.Ellipsis)
		if i == cur && m.focus == focusList {
			name = bold.Render(name)
		}
		out = append(out, mark+" "+box+" "+name+tail)
	}
	return pad(out, height)
}

func (m *Model) detailLines(width, height int) []string {
	g := m.cfg.Glyphs
	b := m.current()
	if b == nil {
		return pad(nil, height)
	}
	out := []string{g.Branch + " " + bold.Render(clean(b.Name))}
	if p := b.PR; p != nil {
		state := strings.ToLower(p.State)
		if p.Draft {
			state = "draft"
		}
		line := fmt.Sprintf("PR #%d %s", p.Number, state)
		if p.MergedAt != nil {
			line += " " + p.MergedAt.Format("2006-01-02")
		}
		out = append(out, line, "  "+clean(p.Title))
	}
	for _, p := range b.PRs {
		if len(b.PRs) > 1 {
			mark := " "
			if p.Selected {
				mark = "*"
			}
			out = append(out, dim.Render(fmt.Sprintf(" %s #%d %s into %s", mark, p.Number, strings.ToLower(p.State), clean(p.Base))))
		}
	}
	out = append(out, fmt.Sprintf("%d ahead, %d behind %s", b.Ahead, b.Behind, clean(m.res.BaseRef)))
	why := b.Reason
	if n := len(b.Evidence); n > 0 && b.Group != engine.GroupNotInMain {
		why = b.Evidence[n-1].Detail
	}
	out = append(out, wrap("Proof: "+clean(why), width)...)
	if b.Stale {
		out = append(out, styled(yellow, wrap(g.Warn+" stale: no commit for "+relAge(m.cfg.Now(), b.LastCommit)+" and not merged", width))...)
	}
	for _, x := range b.Blockers {
		out = append(out, styled(red, wrap(g.Blocked+" "+clean(x), width))...)
	}
	for _, x := range b.Warnings {
		out = append(out, styled(yellow, wrap(g.Warn+" "+clean(x), width))...)
	}
	fileStart := len(out) + 2
	if len(b.Files) > 0 {
		out = append(out, "", bold.Render(fmt.Sprintf("Files (%d)", len(b.Files))))
		for i, f := range b.Files {
			marker := f.Marker
			switch marker {
			case "!":
				marker = alarm.Render("!")
			case "~":
				marker = yellow.Render("~")
			}
			path := clean(f.Path)
			if f.OldPath != "" {
				path = clean(f.OldPath) + " -> " + path
			}
			if f.Marker == "!" {
				path = red.Render(path)
			}
			cur := " "
			if m.focus == focusFiles && i == m.fileCur {
				cur, path = ">", reverse.Render(path)
			}
			out = append(out, fmt.Sprintf("%s %s %s %s", cur, marker, f.Status, path))
		}
	}
	if m.focus == focusFiles {
		// Scroll the whole pane so the selected file stays visible.
		if start := window(fileStart+m.fileCur, len(out), height); start > 0 {
			out = out[start:]
		}
	}
	return pad(out, height)
}

func styled(s lipgloss.Style, lines []string) []string {
	for i := range lines {
		lines[i] = s.Render(lines[i])
	}
	return lines
}

func wrap(s string, width int) []string {
	if width < 1 {
		return nil
	}
	return strings.Split(lipgloss.Wrap(s, width, ""), "\n")
}

func (m *Model) footer() string {
	switch {
	case m.prompt == promptComment:
		return "protect " + clean(m.protect) + " - comment (optional): " + clean(m.input) + "_   enter save, esc cancel"
	case m.prompt == promptIgnore:
		return ".gh-deadhead.yml is untracked: g add to .gitignore, e add to .git/info/exclude, l leave it"
	case m.filtering:
		return "filter: " + clean(m.filter) + "_   enter keep, esc clear"
	case m.status != "":
		return m.status
	case m.focus == focusFiles:
		return "up/down file   enter diff   esc back   ? help   q quit"
	}
	s := "space select  a all  d delete  c confidence  s sort  / filter  o open PR  enter files  tab next  ? help  q quit"
	if m.filter != "" {
		s = "[filter: " + clean(m.filter) + "] " + s
	}
	return s
}

func (m *Model) pickerLines(height int) []string {
	out := []string{bold.Render("Confidence threshold"), ""}
	for i, l := range levels {
		cur := "  "
		if i == m.pickerCur {
			cur = m.cfg.Glyphs.Cursor + " "
		}
		out = append(out, cur+badge(l)+" "+l.String())
		if i == m.pickerCur {
			out = append(out, "      "+dim.Render(levelHelp[l]))
		}
	}
	out = append(out, "", "enter apply   esc cancel")
	return pad(out, height)
}

func helpLines(height int) []string {
	return pad([]string{
		bold.Render("Keys"),
		"  up/down, j/k     move",
		"  tab, 1 2 3       switch group",
		"  space            select a branch",
		"  a                select or clear all at or above the threshold",
		"  c                confidence threshold",
		"  s                sort by level, name or age",
		"  /                filter by name",
		"  o                open the pull request",
		"  enter            files, then a file's diff",
		"  b (in a diff)    vs base now / vs merge-base",
		"  d                delete the selected branches (asks first)",
		"  p                protect the branch in .gh-deadhead.yml",
		"  t                show only stale branches (--stale)",
		"  m                file diff vs merge-base in your pager (pager: true)",
		"  q                quit",
		"",
		"File markers: = same as base now   ~ base moved on   ! never in base",
	}, height)
}

func (m *Model) diffLines() []string {
	b := m.current()
	if b == nil || m.fileCur >= len(b.Files) {
		return []string{"no file"}
	}
	mode, other := "vs base now", "vs merge-base"
	if !m.diffVsBase {
		mode, other = other, mode
	}
	out := []string{bold.Render(clean(b.Name)+"  "+clean(b.Files[m.fileCur].Path)) + "  (" + mode + ")",
		strings.Repeat(m.cfg.Glyphs.Rule, m.width)}
	out = append(out, pad(strings.Split(m.diff.View(), "\n"), max(m.height-3, 1))...)
	return append(out, "up/down scroll   b "+other+"   esc back")
}

// colorDiff sanitizes and colors unified diff text.
func colorDiff(text string) string {
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return dim.Render("no differences")
	}
	lines := strings.Split(text, "\n")
	inHunk := false
	for i, raw := range lines {
		l := clean(raw)
		switch {
		case strings.HasPrefix(l, "diff --git"):
			inHunk = false
			l = bold.Render(l)
		case strings.HasPrefix(l, "@@"):
			inHunk = true
			l = cyan.Render(l)
		case !inHunk:
			l = bold.Render(l)
		case strings.HasPrefix(l, "+"):
			l = green.Render(l)
		case strings.HasPrefix(l, "-"):
			l = red.Render(l)
		}
		lines[i] = l
	}
	return strings.Join(lines, "\n")
}
