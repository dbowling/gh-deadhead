package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/dbowling/gh-deadhead/internal/prune"
	"github.com/dbowling/gh-deadhead/internal/stash"
)

// BranchLabel names a stash's branch for display.
func BranchLabel(s stash.Stash) string {
	switch {
	case s.Branch != "":
		return s.Branch
	case s.Autostash:
		return "(autostash)"
	}
	return "branch unknown"
}

// StashFlags describes a stash in words.
func StashFlags(s stash.Stash) []string {
	var out []string
	for _, f := range []struct {
		on   bool
		text string
	}{
		{s.BranchDeleted, "branch deleted"},
		{s.BranchPrunable, "branch prunable"},
		{s.OnBase, "made on base"},
		{s.Autostash, "autostash"},
		{s.InBase, "tracked changes all in base history"},
		{s.Untracked, "has untracked files"},
	} {
		if f.on {
			out = append(out, f.text)
		}
	}
	return out
}

// SortStashes orders newest first, or by branch then newest. Grouping implies
// branch order; unknown branches go last.
func SortStashes(list []stash.Stash, byBranch, group bool) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if (byBranch || group) && a.Branch != b.Branch {
			if a.Branch == "" || b.Branch == "" {
				return b.Branch == ""
			}
			return a.Branch < b.Branch
		}
		return a.Index < b.Index
	})
}

// StashConfig connects the stash view to the repository.
type StashConfig struct {
	Load     func(ctx context.Context) ([]stash.Stash, error)
	Annotate func(ctx context.Context, list []stash.Stash) ([]stash.Stash, error)
	Diff     func(ctx context.Context, s stash.Stash, f stash.File) (string, error)
	Drop     func(ctx context.Context, shas []string) (prune.StashReport, error)
	Glyphs   Glyphs
	Now      func() time.Time
}

type stashMode int

const (
	stashList stashMode = iota
	stashFiles
	stashDiff
	stashConfirm
	stashDropping
	stashReport
)

type (
	stashesMsg struct {
		gen  int
		list []stash.Stash
		err  error
	}
	flagsMsg struct {
		gen  int
		list []stash.Stash
		err  error
	}
	stashDiffMsg struct {
		text string
		err  error
	}
	droppedMsg struct {
		rep prune.StashReport
		err error
	}
)

// StashModel is the stash browser. Nothing is ever preselected.
type StashModel struct {
	cfg    StashConfig
	ctx    context.Context
	cancel context.CancelFunc

	gen      int // ignores late results from before a reload
	list     []stash.Stash
	loaded   bool
	err      error
	mode     stashMode
	cursor   int
	fileCur  int
	selected map[int]bool // by listed index, which is unique
	byBranch bool
	group    bool
	help     bool
	status   string
	width    int
	height   int
	view     viewport.Model
}

// NewStash builds the stash browser.
func NewStash(ctx context.Context, cfg StashConfig) *StashModel {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	ctx, cancel := context.WithCancel(ctx)
	return &StashModel{cfg: cfg, ctx: ctx, cancel: cancel, selected: map[int]bool{}, width: 80, height: 24, view: viewport.New()}
}

// Err is the loading error, if any.
func (m *StashModel) Err() error { return m.err }

// Init implements tea.Model.
func (m *StashModel) Init() tea.Cmd {
	m.gen++
	gen, ctx, load := m.gen, m.ctx, m.cfg.Load
	return func() tea.Msg {
		list, err := load(ctx)
		return stashesMsg{gen, list, err}
	}
}

func (m *StashModel) current() *stash.Stash {
	if len(m.list) == 0 {
		return nil
	}
	m.cursor = min(max(m.cursor, 0), len(m.list)-1)
	return &m.list[m.cursor]
}

func (m *StashModel) resort() {
	cur := -1
	if s := m.current(); s != nil {
		cur = s.Index
	}
	SortStashes(m.list, m.byBranch, m.group)
	for i, s := range m.list {
		if s.Index == cur {
			m.cursor = i
		}
	}
}

// Update implements tea.Model.
func (m *StashModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.size()
	case stashesMsg:
		if msg.gen != m.gen {
			break
		}
		if msg.err != nil {
			m.err = msg.err
			return m.quit()
		}
		m.list, m.loaded = msg.list, true
		m.resort()
		if m.cfg.Annotate == nil || len(m.list) == 0 {
			break
		}
		gen, ctx, annotate := m.gen, m.ctx, m.cfg.Annotate
		list := append([]stash.Stash(nil), m.list...)
		m.status = "checking branches" + m.cfg.Glyphs.Ellipsis
		return m, func() tea.Msg {
			out, err := annotate(ctx, list)
			return flagsMsg{gen, out, err}
		}
	case flagsMsg:
		if msg.gen != m.gen {
			break
		}
		if msg.err != nil {
			m.status = "branch flags unavailable: " + clean(msg.err.Error())
			break
		}
		byIndex := map[int]stash.Stash{}
		for _, s := range msg.list {
			byIndex[s.Index] = s
		}
		for i := range m.list {
			if s, ok := byIndex[m.list[i].Index]; ok {
				m.list[i] = s
			}
		}
		m.status = ""
	case stashDiffMsg:
		if m.mode == stashDiff {
			if msg.err != nil {
				m.view.SetContent("error: " + clean(msg.err.Error()))
			} else {
				m.view.SetContent(colorDiff(msg.text))
			}
		}
	case droppedMsg:
		m.showReport(msg)
	case tea.KeyPressMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m *StashModel) quit() (tea.Model, tea.Cmd) {
	m.cancel()
	return m, tea.Quit
}

func (m *StashModel) size() {
	m.view.SetWidth(max(m.width, 1))
	m.view.SetHeight(max(m.height-3, 1))
}

func (m *StashModel) show(text string) {
	m.size()
	m.view.SetContent(text)
	m.view.GotoTop()
}

func (m *StashModel) chosen() []stash.Stash {
	var out []stash.Stash
	for _, s := range m.list {
		if m.selected[s.Index] {
			out = append(out, s)
		}
	}
	return out
}

func (m *StashModel) key(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if m.mode == stashDropping {
		return m, nil // never interrupt a drop
	}
	if k == "ctrl+c" {
		return m.quit()
	}
	if m.help {
		m.help = false
		return m, nil
	}
	switch m.mode {
	case stashConfirm:
		switch k {
		case "y":
			var shas []string
			for _, s := range m.chosen() {
				shas = append(shas, s.SHA)
			}
			m.mode = stashDropping
			ctx, drop := context.WithoutCancel(m.ctx), m.cfg.Drop
			return m, func() tea.Msg {
				rep, err := drop(ctx, shas)
				return droppedMsg{rep, err}
			}
		case "n", "esc", "q":
			m.mode, m.status = stashList, "nothing dropped"
			return m, nil
		}
	case stashReport:
		switch k {
		case "q":
			return m.quit()
		case "enter", "esc":
			// Indexes have shifted, so read the list again.
			m.mode, m.list, m.loaded, m.selected, m.cursor = stashList, nil, false, map[int]bool{}, 0
			return m, m.Init()
		}
	case stashDiff:
		if k == "esc" || k == "q" || k == "h" || k == "left" {
			m.mode = stashFiles
			return m, nil
		}
	case stashFiles:
		s := m.current()
		switch k {
		case "esc", "q", "h", "left":
			m.mode = stashList
		case "up", "k":
			m.fileCur = max(m.fileCur-1, 0)
		case "down", "j":
			m.fileCur = min(m.fileCur+1, len(s.Files)-1)
		case "enter", "l", "right":
			if m.fileCur < len(s.Files) {
				m.mode = stashDiff
				m.show("loading" + m.cfg.Glyphs.Ellipsis)
				x, f, ctx, diff := *s, s.Files[m.fileCur], m.ctx, m.cfg.Diff
				return m, func() tea.Msg {
					text, err := diff(ctx, x, f)
					return stashDiffMsg{text, err}
				}
			}
		}
		return m, nil
	case stashList:
		switch k {
		case "q":
			return m.quit()
		case "?":
			m.help = true
		case "up", "k":
			m.cursor = max(m.cursor-1, 0)
		case "down", "j":
			m.cursor = min(m.cursor+1, max(len(m.list)-1, 0))
		case "space":
			if s := m.current(); s != nil {
				m.selected[s.Index] = !m.selected[s.Index]
			}
		case "s":
			m.byBranch = !m.byBranch
			m.resort()
		case "g":
			m.group = !m.group
			m.resort()
		case "enter", "l", "right":
			if s := m.current(); s != nil && len(s.Files) > 0 {
				m.mode, m.fileCur = stashFiles, 0
			}
		case "d":
			if len(m.chosen()) == 0 {
				m.status = "nothing selected (space selects)"
				break
			}
			out := []string{red.Bold(true).Render(fmt.Sprintf("Drop %d stash(es)", len(m.chosen()))),
				"Each is saved first; `gh deadhead undo` puts it back.", ""}
			for _, s := range m.chosen() {
				out = append(out, fmt.Sprintf("  %.8s  %s  %s", s.SHA, clean(BranchLabel(s)), clean(s.Subject)))
			}
			m.mode = stashConfirm
			m.show(strings.Join(out, "\n"))
		}
		return m, nil
	}
	var cmd tea.Cmd
	m.view, cmd = m.view.Update(msg)
	return m, cmd
}

func (m *StashModel) showReport(msg droppedMsg) {
	out := []string{green.Bold(true).Render(fmt.Sprintf("Dropped %d stash(es).", len(msg.rep.Dropped)))}
	for _, e := range msg.rep.Dropped {
		out = append(out, fmt.Sprintf("  %.8s  restore: gh deadhead undo %s", e.SHA, e.Name))
	}
	for _, f := range msg.rep.Failed {
		out = append(out, red.Render("  not dropped: "+clean(f.Name)+": "+clean(f.Reason)))
	}
	if msg.err != nil {
		out = append(out, red.Render("error: "+clean(msg.err.Error())))
	}
	m.mode = stashReport
	m.show(strings.Join(out, "\n"))
}

// View implements tea.Model.
func (m *StashModel) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m *StashModel) render() string {
	g := m.cfg.Glyphs
	body := max(m.height-3, 1)
	title, hint := fmt.Sprintf("Stashes (%d)", len(m.list)), "space select   enter files   d drop   s sort   g group   ? help   q quit"
	var lines []string
	switch {
	case m.help:
		title, hint = "Help", "any key closes"
		lines = []string{"  up/down, j/k   move", "  space          select", "  enter          files, then a file's diff", "  esc            back",
			"  s              sort by date or branch", "  g              group by branch", "  d              drop selected (asks first)", "  q              quit"}
	case m.mode == stashConfirm:
		title, hint, lines = "Confirm", "y drop   n cancel   up/down scroll", strings.Split(m.view.View(), "\n")
	case m.mode == stashDropping:
		title, hint = "Dropping"+g.Ellipsis, "please wait"
	case m.mode == stashReport:
		title, hint, lines = "Done", "enter back to the list   q quit", strings.Split(m.view.View(), "\n")
	case m.mode == stashDiff:
		s := m.current()
		f := s.Files[m.fileCur]
		title, hint = f.Part+": "+clean(f.Path), "up/down scroll   esc back"
		lines = strings.Split(m.view.View(), "\n")
	case !m.loaded:
		lines = []string{"loading" + g.Ellipsis}
	case len(m.list) == 0:
		lines = []string{"no stashes"}
	default:
		if m.mode == stashFiles {
			hint = "enter diff   esc back"
		}
		left := max(m.width/2, 20)
		rows, detail := m.listPane(left, body), m.detailPane(max(m.width-left-3, 10), body)
		for i := range body {
			lines = append(lines, fit(at(rows, i), left, g.Ellipsis)+" "+dim.Render(g.Sep)+" "+at(detail, i))
		}
	}
	switch {
	case m.status != "" && m.mode == stashList && !m.help:
		hint = m.status
	case !m.help && m.mode != stashDropping:
		hint = hints(hint)
	}
	out := []string{magenta.Bold(true).Render(title), rule(g, m.width)}
	out = append(out, pad(lines, body)...)
	return strings.Join(append(out, hint), "\n")
}

func at(lines []string, i int) string {
	if i < len(lines) {
		return lines[i]
	}
	return ""
}

func (m *StashModel) listPane(width, height int) []string {
	g := m.cfg.Glyphs
	var lines []string
	cur, last := 0, "\x00"
	for i, s := range m.list {
		if m.group && s.Branch != last {
			last = s.Branch
			lines = append(lines, bold.Render(clean(BranchLabel(s))))
		}
		mark, box := strings.Repeat(" ", lipgloss.Width(g.Cursor)), g.Unchecked
		if m.selected[s.Index] {
			box = g.Checked
		}
		label := clean(BranchLabel(s))
		if m.group {
			label = clean(s.Subject)
		}
		if i == m.cursor {
			mark, cur = g.Cursor, len(lines)
		}
		date, count := s.Time.Format("01-02"), fmt.Sprintf("(%d)", s.FileCount)
		if i != m.cursor { // the cursor row is one solid reversed bar
			date, count = dim.Render(date), dim.Render(count)
			if m.selected[s.Index] {
				box = green.Render(box)
			}
		}
		line := fit(fmt.Sprintf("%s%s %s %s %s", mark, box, date, label, count), width, g.Ellipsis)
		if i == m.cursor {
			line = reverse.Render(line)
		}
		lines = append(lines, line)
	}
	from := window(cur, len(lines), height)
	return lines[from:min(from+height, len(lines))]
}

func (m *StashModel) detailPane(width, height int) []string {
	s := m.current()
	lines := wrap(clean(s.Subject), width)
	lines = append(lines, dim.Render("branch: ")+cyan.Render(clean(BranchLabel(*s))), dim.Render("date:   ")+s.Time.Format("2006-01-02 15:04"),
		dim.Render("commit: ")+yellow.Render(fmt.Sprintf("%.12s", s.SHA)))
	for _, f := range StashFlags(*s) {
		lines = append(lines, styled(yellow, wrap(m.cfg.Glyphs.Warn+" "+f, width))...)
	}
	lines = append(lines, "")
	cur, part := 0, ""
	var files []string
	for i, f := range s.Files {
		if f.Part != part {
			part = f.Part
			files = append(files, bold.Render(part))
		}
		line := fit("  "+f.Status+" "+clean(f.Path), width, m.cfg.Glyphs.Ellipsis)
		if m.mode == stashFiles && i == m.fileCur {
			line, cur = reverse.Render(line), len(files)
		}
		files = append(files, line)
	}
	room := max(height-len(lines), 1)
	from := window(cur, len(files), room)
	return append(lines, files[from:min(from+room, len(files))]...)
}
