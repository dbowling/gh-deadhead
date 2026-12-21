// Package tui is the terminal UI.
package tui

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	"github.com/dbowling/gh-deadhead/internal/config"
	"github.com/dbowling/gh-deadhead/internal/engine"
	"github.com/dbowling/gh-deadhead/internal/prune"
)

// Config wires the model to the outside world, so tests can replace it.
type Config struct {
	// Load runs the analysis, reporting the plain branch list early.
	Load func(ctx context.Context, onList func([]engine.Branch)) (*engine.Result, error)
	// Diff returns the raw diff of a file, against the base now or the merge-base.
	Diff func(ctx context.Context, b *engine.Branch, f engine.File, vsBase bool) (string, error)
	// Plan and Delete remove branches; both nil means read-only.
	// remote adds remote-branch deletions that meet the threshold to the plan.
	Plan   func(ctx context.Context, res *engine.Result, names []string, remote bool, threshold engine.Level) prune.Plan
	Delete func(ctx context.Context, res *engine.Result, p prune.Plan) (prune.Report, error)
	Open   func(url string) error
	// Protect adds a branch to the repository config and reports how git sees
	// that file; Ignore adds it to .gitignore, or info/exclude when local.
	Protect func(ctx context.Context, branch, comment string) (config.State, error)
	Ignore  func(ctx context.Context, local bool) error
	// Pager, when set, shows a file's diff with git's own pager.
	Pager     func(b *engine.Branch, f engine.File, vsBase bool) *exec.Cmd
	Glyphs    Glyphs
	Threshold engine.Level
	Now       func() time.Time
}

type focus int

const (
	focusList focus = iota
	focusFiles
	focusDiff
)

var tabGroups = []engine.Group{engine.GroupClearly, engine.GroupProbably, engine.GroupNotInMain}

var tabTitles = []string{"Clearly merged", "Probably merged", "Not in main"}

var sortNames = []string{"level", "name", "age"}

// Model is the Bubble Tea model.
type Model struct {
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc
	msgs   chan tea.Msg

	width, height int

	res     *engine.Result
	quick   []engine.Branch
	loadErr error

	threshold engine.Level
	tab       int
	cursor    [3]int
	selected  map[string]bool
	sortMode  int
	filter    string
	filtering bool
	focus     focus
	fileCur   int
	status    string

	picker    bool
	pickerCur int
	help      bool

	diff       viewport.Model
	diffVsBase bool

	screen    screenKind
	plan      prune.Plan
	prompt    promptKind
	input     string
	protect   string // the branch being protected
	keep      map[string]bool
	staleOnly bool
	// withRemote is this batch's opt-in to delete remote branches.
	withRemote bool
}

type listMsg []engine.Branch

type doneMsg struct {
	res *engine.Result
	err error
}

type diffMsg struct {
	branch, path string
	vsBase       bool
	text         string
	err          error
}

type openedMsg struct{ err error }

// New builds a model.
func New(ctx context.Context, cfg Config) *Model {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Threshold == engine.LevelNone {
		cfg.Threshold = engine.LevelSafe
	}
	ctx, cancel := context.WithCancel(ctx)
	return &Model{cfg: cfg, ctx: ctx, cancel: cancel, threshold: cfg.Threshold,
		selected: map[string]bool{}, msgs: make(chan tea.Msg, 2), diff: viewport.New()}
}

// Err is the analysis error, if it failed.
func (m *Model) Err() error { return m.loadErr }

func (m *Model) wait() tea.Cmd {
	return func() tea.Msg { return <-m.msgs }
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd {
	go func() {
		res, err := m.cfg.Load(m.ctx, func(b []engine.Branch) { m.msgs <- listMsg(b) })
		m.msgs <- doneMsg{res, err}
	}()
	return m.wait()
}

// rows is the current tab's branches after filtering and sorting.
func (m *Model) rows() []*engine.Branch {
	if m.res == nil {
		return nil
	}
	var out []*engine.Branch
	needle := strings.ToLower(m.filter)
	for _, b := range m.res.Branches {
		if b.Group == tabGroups[m.tab] && (!m.staleOnly || b.Stale) && strings.Contains(strings.ToLower(b.Name), needle) {
			out = append(out, b)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch sortNames[m.sortMode] {
		case "name":
			return a.Name < b.Name
		case "age": // oldest first
			return a.LastCommit.Before(b.LastCommit)
		}
		if a.Level != b.Level {
			return a.Level > b.Level
		}
		return a.Name < b.Name
	})
	return out
}

func (m *Model) anyStale() bool {
	return m.res != nil && slices.ContainsFunc(m.res.Branches, func(b *engine.Branch) bool { return b.Stale })
}

func (m *Model) toggleStale() {
	if !m.staleOnly && !m.anyStale() {
		m.status = "no stale branches (set --stale, such as 90d)"
		return
	}
	m.staleOnly, m.cursor = !m.staleOnly, [3]int{}
	m.status = "showing all branches"
	if m.staleOnly {
		// Stale branches are all unmerged.
		m.tab, m.status = slices.Index(tabGroups[:], engine.GroupNotInMain), "showing stale branches only (t for all)"
	}
}

func (m *Model) current() *engine.Branch {
	rows := m.rows()
	if len(rows) == 0 {
		return nil
	}
	m.cursor[m.tab] = min(max(m.cursor[m.tab], 0), len(rows)-1)
	return rows[m.cursor[m.tab]]
}

// preselect resets the selection to unblocked branches at the threshold.
func (m *Model) preselect() {
	m.selected = map[string]bool{}
	for _, b := range m.res.Branches {
		if b.Selectable && b.Level >= m.threshold {
			m.selected[b.Name] = true
		}
	}
}

// Selected returns the names of the checked branches, sorted.
func (m *Model) Selected() []string {
	out := []string{}
	for n, on := range m.selected {
		if on {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.sizeDiff()
	case listMsg:
		m.quick = msg
		return m, m.wait()
	case doneMsg:
		m.res, m.loadErr = msg.res, msg.err
		if m.res != nil {
			m.preselect()
			m.restoreSelection()
		}
	case diffMsg:
		// Drop a late answer for a file or mode no longer shown.
		if b := m.current(); m.focus == focusDiff && b != nil && b.Name == msg.branch &&
			m.fileCur < len(b.Files) && b.Files[m.fileCur].Path == msg.path && msg.vsBase == m.diffVsBase {
			if msg.err != nil {
				m.diff.SetContent("error: " + clean(msg.err.Error()))
			} else {
				m.diff.SetContent(colorDiff(msg.text))
			}
			m.diff.GotoTop()
		}
	case planMsg:
		if (m.screen == screenBrowse || m.screen == screenConfirm) && m.res != nil {
			m.showPlan(prune.Plan(msg))
		}
	case reportMsg:
		m.showReport(msg)
	case protectedMsg:
		return m, m.afterProtect(msg)
	case ignoredMsg:
		return m, m.afterIgnore(msg)
	case pagerMsg:
		if msg.err != nil {
			m.status = "pager failed: " + clean(msg.err.Error())
		}
	case openedMsg:
		if msg.err != nil {
			m.status = "could not open the browser: " + clean(msg.err.Error())
		}
	case tea.KeyPressMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m *Model) quit() (tea.Model, tea.Cmd) {
	m.cancel()
	return m, tea.Quit
}

func (m *Model) key(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if m.screen != screenBrowse {
		return m.screenKey(msg)
	}
	if k == "ctrl+c" {
		return m.quit()
	}
	if m.res == nil {
		if k == "q" || k == "esc" {
			return m.quit()
		}
		return m, nil
	}
	m.status = ""
	switch {
	case m.help:
		m.help = false
		return m, nil
	case m.picker:
		m.pickerKey(k)
		return m, nil
	case m.prompt != promptNone:
		return m, m.promptKey(msg)
	case m.filtering:
		m.filterKey(msg)
		return m, nil
	case m.focus == focusDiff:
		return m.diffKey(msg)
	}
	switch k {
	case "q":
		return m.quit()
	case "?":
		m.help = true
	case "c":
		m.picker = true
		m.pickerCur = int(engine.LevelSafe - m.threshold)
	case "t":
		m.toggleStale()
	case "o":
		return m, m.openPR()
	case "m":
		if m.cfg.Pager != nil && m.focus == focusFiles {
			return m, m.openPager(false)
		}
	case "d":
		return m, m.startDelete()
	case "p":
		m.startProtect()
	case "s":
		m.sortMode = (m.sortMode + 1) % len(sortNames)
		m.cursor = [3]int{}
		m.focus = focusList
	case "/":
		m.filtering = true
		m.focus = focusList
	case "tab", "shift+tab", "1", "2", "3":
		switch k {
		case "tab":
			m.tab = (m.tab + 1) % 3
		case "shift+tab":
			m.tab = (m.tab + 2) % 3
		default:
			m.tab = int(k[0] - '1')
		}
		m.focus, m.fileCur = focusList, 0
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "space":
		m.toggle()
	case "a":
		m.selectAll()
	case "enter", "right", "l":
		return m.enter()
	case "esc", "left", "h":
		if m.focus == focusFiles {
			m.focus = focusList
		} else if k == "esc" {
			m.filter = ""
		}
	}
	return m, nil
}

func (m *Model) move(d int) {
	if m.focus == focusFiles {
		if b := m.current(); b != nil {
			m.fileCur = min(max(m.fileCur+d, 0), max(len(b.Files)-1, 0))
		}
		return
	}
	m.cursor[m.tab] = min(max(m.cursor[m.tab]+d, 0), max(len(m.rows())-1, 0))
	m.fileCur = 0
}

func (m *Model) toggle() {
	b := m.current()
	switch {
	case b == nil:
	case len(b.Blockers) > 0:
		m.status = "cannot select: " + clean(strings.Join(b.Blockers, "; "))
	case !b.Selectable:
		m.status = "cannot select: not in main"
	default:
		m.selected[b.Name] = !m.selected[b.Name]
	}
}

// selectAll checks every branch at or above the threshold, on all tabs, or
// clears them when they are all checked already.
func (m *Model) selectAll() {
	var names []string
	all := true
	for _, b := range m.res.Branches {
		if b.Selectable && b.Level >= m.threshold {
			names = append(names, b.Name)
			all = all && m.selected[b.Name]
		}
	}
	for _, n := range names {
		m.selected[n] = !all
	}
}

func (m *Model) enter() (tea.Model, tea.Cmd) {
	b := m.current()
	if b == nil {
		return m, nil
	}
	if len(b.Files) == 0 {
		m.status = "no changed files to show"
		return m, nil
	}
	if m.focus == focusList {
		m.focus, m.fileCur = focusFiles, 0
		return m, nil
	}
	if m.cfg.Pager != nil {
		return m, m.openPager(true)
	}
	m.focus = focusDiff
	m.diffVsBase = true
	return m, m.loadDiff()
}

func (m *Model) loadDiff() tea.Cmd {
	b := m.current()
	if b == nil || m.fileCur >= len(b.Files) {
		return nil
	}
	f, vs, ctx := b.Files[m.fileCur], m.diffVsBase, m.ctx
	m.diff.SetContent("loading" + m.cfg.Glyphs.Ellipsis)
	m.sizeDiff()
	return func() tea.Msg {
		text, err := m.cfg.Diff(ctx, b, f, vs)
		return diffMsg{branch: b.Name, path: f.Path, vsBase: vs, text: text, err: err}
	}
}

func (m *Model) sizeDiff() {
	m.diff.SetWidth(max(m.width, 1))
	m.diff.SetHeight(max(m.height-3, 1))
}

func (m *Model) diffKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q", "h", "left":
		m.focus = focusFiles
		return m, nil
	case "b":
		m.diffVsBase = !m.diffVsBase
		return m, m.loadDiff()
	}
	var cmd tea.Cmd
	m.diff, cmd = m.diff.Update(msg)
	return m, cmd
}

func (m *Model) filterKey(msg tea.KeyPressMsg) {
	switch msg.String() {
	case "enter":
		m.filtering = false
		return
	case "esc":
		m.filtering, m.filter = false, ""
	case "backspace":
		if r := []rune(m.filter); len(r) > 0 {
			m.filter = string(r[:len(r)-1])
		}
	default:
		m.filter += clean(msg.Text)
	}
	m.cursor = [3]int{}
}

var levels = []engine.Level{engine.LevelSafe, engine.LevelBehindRemote, engine.LevelRisky}

var levelHelp = map[engine.Level]string{
	engine.LevelSafe:         "Only branches proven to be in the base.",
	engine.LevelBehindRemote: "Also branches whose merged remote or PR had commits you never pulled.",
	engine.LevelRisky:        "Also guesses: force-pushed tips, or file versions seen in base history.",
}

func (m *Model) pickerKey(k string) {
	switch k {
	case "up", "k":
		m.pickerCur = max(m.pickerCur-1, 0)
	case "down", "j":
		m.pickerCur = min(m.pickerCur+1, len(levels)-1)
	case "enter":
		m.threshold = levels[m.pickerCur]
		m.preselect()
		m.picker = false
		m.status = fmt.Sprintf("threshold %s: %d selected", m.threshold, len(m.Selected()))
	case "esc", "q", "c":
		m.picker = false
	}
}

func (m *Model) openPR() tea.Cmd {
	b := m.current()
	if b == nil || b.PR == nil {
		m.status = "no pull request for this branch"
		return nil
	}
	u, err := url.Parse(b.PR.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		m.status = "the pull request has no web address"
		return nil
	}
	open, target := m.cfg.Open, u.String()
	return func() tea.Msg { return openedMsg{open(target)} }
}
