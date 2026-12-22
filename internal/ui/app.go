package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
	"github.com/dikesh/lazygcp/internal/services/logs"
)

type viewMode int

const (
	modeBrowse viewMode = iota
	modeFilter
	modePalette
	modeDescribe
	modeLogs
	modeProjects
	modeConfirm
	modeHelp
)

const cacheTTL = 60 * time.Second

type cacheEntry struct {
	items     []resource.Item
	fetchedAt time.Time
}

// Config wires dependencies into the root LazyGCP Bubble Tea model.
type Config struct {
	Scope        auth.Scope
	Configs      []auth.GcloudConfig
	Factory      *auth.ClientFactory
	Providers    []resource.Provider
	LogFetcher   logs.Fetcher
	DemoProjects []auth.ProjectInfo
}

// Model is the root Bubble Tea v2 model for LazyGCP.
type Model struct {
	th        theme
	scope     auth.Scope
	configs   []auth.GcloudConfig
	factory   *auth.ClientFactory
	providers []resource.Provider
	logFetch  logs.Fetcher
	demoProjs []auth.ProjectInfo

	width  int
	height int

	activeIdx     int
	paths         map[string]string // per-provider drill-down path (e.g. GCS bucket/prefix)
	cache         map[string]cacheEntry
	items         []resource.Item
	filtered      []resource.Item
	cursor        int
	tableOffset   int
	loading       bool
	loadErr       error
	lastSynced    time.Time
	showInspector bool

	mode viewMode

	spin        spinner.Model
	filterInput textinput.Model
	paletteIn   textinput.Model
	confirmIn   textinput.Model
	projInput   textinput.Model

	// Describe YAML viewer state (line cursor, search, value yank)
	descTitle     string
	descRawYAML   string
	descRawLines  []string
	descHiLines   []string
	descCursor    int
	descOffset    int
	descLoading   bool
	descErr       error
	descSearching bool
	descSearchIn  textinput.Model
	descMatches   []int
	descMatchIdx  int

	// Live log viewer state
	logVP      viewport.Model
	logTitle   string
	logFilter  string
	logEntries []logs.Entry
	logLoading bool
	logPaused  bool
	logErr     error
	logPollSeq int

	// Project switcher state
	projects     []auth.ProjectInfo
	projFiltered []auth.ProjectInfo
	projCursor   int
	projLoading  bool
	projErr      error

	// Confirm modal state
	pendingAction *resource.Action
	pendingItem   resource.Item

	// Status toast
	toastText string
	toastErr  bool
	toastSeq  int
}

// --- Messages ---

type itemsLoadedMsg struct {
	key   string
	items []resource.Item
	err   error
}

type describeLoadedMsg struct {
	title string
	raw   string
	body  string
	err   error
}

type logsLoadedMsg struct {
	seq     int
	entries []logs.Entry
	err     error
}

type logsTickMsg struct {
	seq int
}

type projectsLoadedMsg struct {
	projects []auth.ProjectInfo
	err      error
}

type actionDoneMsg struct {
	res resource.ActionResult
	err error
}

type execDoneMsg struct {
	label string
	err   error
}

type clearToastMsg struct {
	seq int
}

func NewModel(cfg Config) Model {
	th := defaultTheme()

	sp := spinner.New(spinner.WithSpinner(spinner.MiniDot))
	sp.Style = lipgloss.NewStyle().Foreground(th.accent)

	fi := textinput.New()
	fi.Prompt = "/ "
	fi.Placeholder = "filter..."
	fi.CharLimit = 80

	pi := textinput.New()
	pi.Prompt = ": "
	pi.Placeholder = "gce, run, jobs, build, gcs, gke, logs, proj, ro, q"
	pi.CharLimit = 48

	ci := textinput.New()
	ci.Prompt = "> "
	ci.Placeholder = "type resource name to confirm"
	ci.CharLimit = 128

	pri := textinput.New()
	pri.Prompt = "/ "
	pri.Placeholder = "search projects or gcloud configs..."
	pri.CharLimit = 80

	dsi := textinput.New()
	dsi.Prompt = "/ "
	dsi.Placeholder = "search YAML..."
	dsi.CharLimit = 80

	lvp := viewport.New()
	lvp.SoftWrap = true

	return Model{
		th:            th,
		scope:         cfg.Scope,
		configs:       cfg.Configs,
		factory:       cfg.Factory,
		providers:     cfg.Providers,
		logFetch:      cfg.LogFetcher,
		demoProjs:     cfg.DemoProjects,
		width:         120,
		height:        36,
		paths:         make(map[string]string),
		cache:         make(map[string]cacheEntry),
		showInspector: true,
		spin:          sp,
		filterInput:   fi,
		paletteIn:     pi,
		confirmIn:     ci,
		projInput:     pri,
		descSearchIn:  dsi,
		logVP:         lvp,
	}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(m.spin.Tick, m.fetchActive(true))
}

func (m Model) activeProvider() resource.Provider {
	return m.providers[m.activeIdx]
}

func (m Model) activePath() string {
	return m.paths[m.activeProvider().ID()]
}

func (m Model) cacheKey(providerID, path string) string {
	return m.scope.Project + "|" + providerID + "|" + path
}

func (m Model) selectedItem() (resource.Item, bool) {
	if len(m.filtered) == 0 || m.cursor < 0 || m.cursor >= len(m.filtered) {
		return resource.Item{}, false
	}
	return m.filtered[m.cursor], true
}

func (m *Model) applyFilter() {
	m.filtered = FilterItems(m.items, m.filterInput.Value())
	if m.cursor >= len(m.filtered) {
		m.cursor = max(0, len(m.filtered)-1)
	}
	m.ensureCursorVisible()
}

func (m *Model) ensureCursorVisible() {
	rows := m.tableBodyHeight()
	if rows <= 0 {
		return
	}
	if m.cursor < m.tableOffset {
		m.tableOffset = m.cursor
	}
	if m.cursor >= m.tableOffset+rows {
		m.tableOffset = m.cursor - rows + 1
	}
	if m.tableOffset < 0 {
		m.tableOffset = 0
	}
}

func (m *Model) setToast(text string, isErr bool) tea.Cmd {
	m.toastSeq++
	m.toastText = text
	m.toastErr = isErr
	seq := m.toastSeq
	return tea.Tick(4*time.Second, func(time.Time) tea.Msg {
		return clearToastMsg{seq: seq}
	})
}

func (m *Model) fetchActive(force bool) tea.Cmd {
	prov := m.activeProvider()
	path := m.activePath()
	key := m.cacheKey(prov.ID(), path)

	if !force {
		if ce, ok := m.cache[key]; ok {
			m.items = ce.items
			m.lastSynced = ce.fetchedAt
			m.loadErr = nil
			m.applyFilter()
			if time.Since(ce.fetchedAt) < cacheTTL {
				m.loading = false
				return nil
			}
		}
	}

	m.loading = true
	m.loadErr = nil
	scope := m.scope
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		items, err := prov.List(ctx, scope, path)
		return itemsLoadedMsg{key: key, items: items, err: err}
	}
}

func (m *Model) fetchDescribe(item resource.Item) tea.Cmd {
	prov := m.activeProvider()
	scope := m.scope
	th := m.th
	m.descLoading = true
	m.descErr = nil
	m.descTitle = fmt.Sprintf("%s / %s", prov.Name(), item.Name)
	m.descRawYAML = ""
	m.descRawLines = nil
	m.descHiLines = nil
	m.descCursor = 0
	m.descOffset = 0
	m.descSearching = false
	m.descSearchIn.Blur()
	m.descSearchIn.Reset()
	m.descMatches = nil
	m.descMatchIdx = 0
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		rawObj, err := prov.Describe(ctx, scope, item)
		if err != nil {
			return describeLoadedMsg{title: m.descTitle, err: err}
		}
		raw, hi, err := FormatYAML(rawObj, th)
		return describeLoadedMsg{title: m.descTitle, raw: raw, body: hi, err: err}
	}
}

func (m *Model) fetchLogs(seq int) tea.Cmd {
	m.logLoading = true
	scope := m.scope
	filter := m.logFilter
	fetcher := m.logFetch
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		entries, err := fetcher.Fetch(ctx, scope, filter, 80)
		return logsLoadedMsg{seq: seq, entries: entries, err: err}
	}
}

func (m *Model) scheduleLogPoll(seq int) tea.Cmd {
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg {
		return logsTickMsg{seq: seq}
	})
}

func (m *Model) fetchProjects() tea.Cmd {
	m.projLoading = true
	m.projErr = nil
	if m.scope.Demo {
		projs := m.demoProjs
		return func() tea.Msg {
			return projectsLoadedMsg{projects: projs}
		}
	}
	factory := m.factory
	scope := m.scope
	configs := m.configs
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		projs, err := factory.ListProjects(ctx, scope, configs)
		return projectsLoadedMsg{projects: projs, err: err}
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.resizeComponents()
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd

	case clearToastMsg:
		if msg.seq == m.toastSeq {
			m.toastText = ""
			m.toastErr = false
		}
		return m, nil

	case itemsLoadedMsg:
		curKey := m.cacheKey(m.activeProvider().ID(), m.activePath())
		if msg.err != nil {
			if msg.key == curKey {
				m.loading = false
				m.loadErr = msg.err
			}
			return m, nil
		}
		now := time.Now()
		m.cache[msg.key] = cacheEntry{items: msg.items, fetchedAt: now}
		if msg.key == curKey {
			m.loading = false
			m.loadErr = nil
			m.items = msg.items
			m.lastSynced = now
			m.applyFilter()
		}
		return m, nil

	case describeLoadedMsg:
		m.descLoading = false
		if msg.err != nil {
			m.descErr = msg.err
			return m, nil
		}
		m.descErr = nil
		m.descRawYAML = msg.raw
		m.descRawLines = strings.Split(msg.raw, "\n")
		m.descHiLines = strings.Split(msg.body, "\n")
		m.descCursor = 0
		m.descOffset = 0
		return m, nil

	case logsLoadedMsg:
		if msg.seq != m.logPollSeq || m.mode != modeLogs {
			return m, nil
		}
		m.logLoading = false
		m.logErr = msg.err
		if msg.err == nil {
			wasAtBottom := m.logVP.AtBottom() || len(m.logEntries) == 0
			m.logEntries = msg.entries
			m.renderLogEntries()
			if wasAtBottom {
				m.logVP.GotoBottom()
			}
		}
		if !m.logPaused {
			return m, m.scheduleLogPoll(m.logPollSeq)
		}
		return m, nil

	case logsTickMsg:
		if m.mode == modeLogs && !m.logPaused && msg.seq == m.logPollSeq && !m.logLoading {
			return m, m.fetchLogs(msg.seq)
		}
		return m, nil

	case projectsLoadedMsg:
		m.projLoading = false
		m.projErr = msg.err
		m.projects = msg.projects
		m.filterProjects()
		return m, nil

	case actionDoneMsg:
		if msg.err != nil {
			return m, m.setToast(msg.err.Error(), true)
		}
		var cmds []tea.Cmd
		if msg.res.Clipboard != "" {
			cmds = append(cmds, tea.SetClipboard(msg.res.Clipboard))
		}
		if msg.res.Message != "" {
			cmds = append(cmds, m.setToast(msg.res.Message, false))
		}
		if msg.res.Refresh {
			cmds = append(cmds, m.fetchActive(true))
		}
		return m, tea.Batch(cmds...)

	case execDoneMsg:
		if msg.err != nil {
			return m, m.setToast(fmt.Sprintf("%s exited: %v", msg.label, msg.err), true)
		}
		return m, m.setToast(msg.label+" completed", false)

	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}

	return m, nil
}

func (m *Model) resizeComponents() {
	vpW := max(20, m.width-4)
	m.logVP.SetWidth(vpW)
	m.logVP.SetHeight(max(4, m.height-5))
	m.filterInput.SetWidth(min(44, max(20, m.width-34)))
	m.paletteIn.SetWidth(min(50, max(20, m.width-34)))
	m.confirmIn.SetWidth(min(50, max(20, m.width-16)))
	m.projInput.SetWidth(min(54, max(24, m.width-16)))
	m.descSearchIn.SetWidth(min(44, max(20, m.width-24)))
	m.ensureCursorVisible()
	m.ensureDescCursorVisible()
}

func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}

	switch m.mode {
	case modeFilter:
		return m.handleFilterKey(msg)
	case modePalette:
		return m.handlePaletteKey(msg)
	case modeDescribe:
		return m.handleDescribeKey(msg)
	case modeLogs:
		return m.handleLogsKey(msg)
	case modeProjects:
		return m.handleProjectsKey(msg)
	case modeConfirm:
		return m.handleConfirmKey(msg)
	case modeHelp:
		if key == "esc" || key == "?" || key == "q" || key == "enter" {
			m.mode = modeBrowse
		}
		return m, nil
	default:
		return m.handleBrowseKey(msg)
	}
}

func (m Model) handleBrowseKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q":
		return m, tea.Quit
	case "?":
		m.mode = modeHelp
		return m, nil
	case "j", "down":
		if m.cursor < len(m.filtered)-1 {
			m.cursor++
			m.ensureCursorVisible()
		}
		return m, nil
	case "k", "up":
		if m.cursor > 0 {
			m.cursor--
			m.ensureCursorVisible()
		}
		return m, nil
	case "g", "home":
		m.cursor = 0
		m.ensureCursorVisible()
		return m, nil
	case "G", "end":
		if len(m.filtered) > 0 {
			m.cursor = len(m.filtered) - 1
			m.ensureCursorVisible()
		}
		return m, nil
	case "ctrl+d", "pgdown":
		step := max(1, m.tableBodyHeight()/2)
		m.cursor = min(max(0, len(m.filtered)-1), m.cursor+step)
		m.ensureCursorVisible()
		return m, nil
	case "ctrl+u", "pgup":
		step := max(1, m.tableBodyHeight()/2)
		m.cursor = max(0, m.cursor-step)
		m.ensureCursorVisible()
		return m, nil
	case "tab":
		return m.switchProvider((m.activeIdx + 1) % len(m.providers))
	case "shift+tab":
		return m.switchProvider((m.activeIdx - 1 + len(m.providers)) % len(m.providers))
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		idx := int(msg.String()[0] - '1')
		if idx >= 0 && idx < len(m.providers) {
			return m.switchProvider(idx)
		}
		return m, nil
	case "i":
		m.showInspector = !m.showInspector
		return m, nil
	case "r":
		return m, m.fetchActive(true)
	case "/":
		m.mode = modeFilter
		cmd := m.filterInput.Focus()
		return m, cmd
	case ":":
		m.mode = modePalette
		m.paletteIn.Reset()
		cmd := m.paletteIn.Focus()
		return m, cmd
	case "p":
		m.mode = modeProjects
		m.projInput.Reset()
		m.projCursor = 0
		return m, tea.Batch(m.projInput.Focus(), m.fetchProjects())
	case "esc":
		if m.filterInput.Value() != "" {
			m.filterInput.Reset()
			m.applyFilter()
			return m, nil
		}
		if m.activePath() != "" {
			return m.stepUpPath()
		}
		return m, nil
	case "backspace":
		if m.activePath() != "" {
			return m.stepUpPath()
		}
		return m, nil
	case "enter":
		item, ok := m.selectedItem()
		if !ok {
			return m, nil
		}
		if item.IsContainer && item.NextPath != "" {
			m.paths[m.activeProvider().ID()] = item.NextPath
			m.filterInput.Reset()
			m.cursor = 0
			m.tableOffset = 0
			return m, m.fetchActive(false)
		}
		m.mode = modeDescribe
		m.resizeComponents()
		return m, m.fetchDescribe(item)
	case "d":
		item, ok := m.selectedItem()
		if !ok {
			return m, nil
		}
		m.mode = modeDescribe
		m.resizeComponents()
		return m, m.fetchDescribe(item)
	case "l":
		item, ok := m.selectedItem()
		if !ok {
			return m, nil
		}
		m.mode = modeLogs
		m.logPollSeq++
		m.logPaused = false
		m.logEntries = nil
		m.logErr = nil
		m.logFilter = item.LogFilter
		if m.logFilter == "" {
			m.logFilter = "severity>=INFO"
		}
		m.logTitle = fmt.Sprintf("Logs: %s (%s)", item.Name, m.activeProvider().Name())
		m.resizeComponents()
		m.logVP.SetContent(m.th.metaText.Render("Streaming logs..."))
		return m, m.fetchLogs(m.logPollSeq)
	case "y":
		item, ok := m.selectedItem()
		if !ok || len(item.GcloudCmd) == 0 {
			return m, nil
		}
		cmdStr := resource.FormatCommand(item.GcloudCmd)
		return m, tea.Batch(tea.SetClipboard(cmdStr), m.setToast("Copied: "+cmdStr, false))
	default:
		// Check provider-specific single-key actions on the selected resource.
		item, ok := m.selectedItem()
		if !ok {
			return m, nil
		}
		for _, act := range m.activeProvider().Actions(m.scope, item) {
			if act.Key == msg.String() {
				return m.triggerAction(act, item)
			}
		}
		return m, nil
	}
}

func (m Model) triggerAction(act resource.Action, item resource.Item) (tea.Model, tea.Cmd) {
	if m.scope.ReadOnly && (act.Kind == resource.ActionMutate || act.Kind == resource.ActionDestructive) {
		return m, m.setToast("Blocked by --read-only mode (use `:ro` to toggle)", true)
	}
	if act.Kind == resource.ActionMutate || act.Kind == resource.ActionDestructive {
		actCopy := act
		m.pendingAction = &actCopy
		m.pendingItem = item
		m.confirmIn.Reset()
		m.mode = modeConfirm
		if act.Kind == resource.ActionDestructive {
			return m, m.confirmIn.Focus()
		}
		return m, nil
	}
	return m.executeAction(act, item)
}

func (m Model) executeAction(act resource.Action, item resource.Item) (tea.Model, tea.Cmd) {
	if act.Kind == resource.ActionExec && act.ExecCmd != nil {
		c := act.ExecCmd(m.scope, item)
		label := act.Label
		return m, tea.ExecProcess(c, func(err error) tea.Msg {
			return execDoneMsg{label: label, err: err}
		})
	}
	if act.Run != nil {
		scope := m.scope
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			res, err := act.Run(ctx, scope, item)
			return actionDoneMsg{res: res, err: err}
		}
	}
	return m, nil
}

func (m Model) switchProvider(idx int) (tea.Model, tea.Cmd) {
	if idx == m.activeIdx {
		return m, nil
	}
	m.activeIdx = idx
	m.filterInput.Reset()
	m.cursor = 0
	m.tableOffset = 0
	m.items = nil
	m.filtered = nil
	return m, m.fetchActive(false)
}

func (m Model) stepUpPath() (tea.Model, tea.Cmd) {
	prov := m.activeProvider()
	id := prov.ID()
	if nav, ok := prov.(resource.PathNavigator); ok {
		m.paths[id] = nav.ParentPath(m.paths[id])
	} else {
		m.paths[id] = ""
	}
	m.filterInput.Reset()
	m.cursor = 0
	m.tableOffset = 0
	return m, m.fetchActive(false)
}

func (m Model) handleFilterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.filterInput.Blur()
		m.filterInput.Reset()
		m.applyFilter()
		m.mode = modeBrowse
		return m, nil
	case "enter":
		m.filterInput.Blur()
		m.mode = modeBrowse
		return m, nil
	}
	var cmd tea.Cmd
	m.filterInput, cmd = m.filterInput.Update(msg)
	m.applyFilter()
	return m, cmd
}

func (m Model) handlePaletteKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.paletteIn.Blur()
		m.mode = modeBrowse
		return m, nil
	case "enter":
		cmdText := strings.TrimSpace(strings.ToLower(m.paletteIn.Value()))
		m.paletteIn.Blur()
		m.mode = modeBrowse
		return m.runPaletteCommand(cmdText)
	}
	var cmd tea.Cmd
	m.paletteIn, cmd = m.paletteIn.Update(msg)
	return m, cmd
}

func (m Model) runPaletteCommand(cmdText string) (tea.Model, tea.Cmd) {
	switch cmdText {
	case "", "cancel":
		return m, nil
	case "q", "quit", "exit":
		return m, tea.Quit
	case "ro", "readonly", "read-only":
		m.scope.ReadOnly = !m.scope.ReadOnly
		state := "OFF"
		if m.scope.ReadOnly {
			state = "ON"
		}
		return m, m.setToast("Read-only mode: "+state, false)
	case "p", "proj", "project", "projects", "ctx":
		m.mode = modeProjects
		m.projInput.Reset()
		m.projCursor = 0
		return m, tea.Batch(m.projInput.Focus(), m.fetchProjects())
	case "r", "refresh":
		return m, m.fetchActive(true)
	}
	for i, p := range m.providers {
		if strings.EqualFold(p.ID(), cmdText) || strings.EqualFold(p.Name(), cmdText) {
			return m.switchProvider(i)
		}
		for _, alias := range p.Aliases() {
			if strings.EqualFold(alias, cmdText) {
				return m.switchProvider(i)
			}
		}
	}
	return m, m.setToast("Unknown command: :"+cmdText, true)
}

func (m Model) descBodyHeight() int {
	// top(1) + box borders(2) + bottom(1) = 4
	return max(4, m.height-4)
}

func (m *Model) ensureDescCursorVisible() {
	rows := m.descBodyHeight()
	if m.descCursor < m.descOffset {
		m.descOffset = m.descCursor
	}
	if m.descCursor >= m.descOffset+rows {
		m.descOffset = m.descCursor - rows + 1
	}
	if m.descOffset < 0 {
		m.descOffset = 0
	}
}

func (m *Model) updateDescMatches() {
	q := strings.ToLower(strings.TrimSpace(m.descSearchIn.Value()))
	m.descMatches = nil
	m.descMatchIdx = 0
	if q == "" {
		return
	}
	for i, line := range m.descRawLines {
		if strings.Contains(strings.ToLower(line), q) {
			m.descMatches = append(m.descMatches, i)
		}
	}
	if len(m.descMatches) > 0 {
		// Jump to the first match at or after the current cursor.
		for idx, lineIdx := range m.descMatches {
			if lineIdx >= m.descCursor {
				m.descMatchIdx = idx
				m.descCursor = lineIdx
				m.ensureDescCursorVisible()
				return
			}
		}
		m.descMatchIdx = 0
		m.descCursor = m.descMatches[0]
		m.ensureDescCursorVisible()
	}
}

func (m Model) handleDescribeKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.descSearching {
		switch msg.String() {
		case "esc":
			m.descSearching = false
			m.descSearchIn.Blur()
			m.descSearchIn.Reset()
			m.descMatches = nil
			return m, nil
		case "enter":
			m.descSearching = false
			m.descSearchIn.Blur()
			return m, nil
		}
		var cmd tea.Cmd
		m.descSearchIn, cmd = m.descSearchIn.Update(msg)
		m.updateDescMatches()
		return m, cmd
	}

	switch msg.String() {
	case "esc":
		if m.descSearchIn.Value() != "" {
			m.descSearchIn.Reset()
			m.descMatches = nil
			return m, nil
		}
		m.mode = modeBrowse
		return m, nil
	case "q", "d":
		m.mode = modeBrowse
		return m, nil
	case "/":
		m.descSearching = true
		return m, m.descSearchIn.Focus()
	case "n":
		if len(m.descMatches) > 0 {
			m.descMatchIdx = (m.descMatchIdx + 1) % len(m.descMatches)
			m.descCursor = m.descMatches[m.descMatchIdx]
			m.ensureDescCursorVisible()
		}
		return m, nil
	case "N":
		if len(m.descMatches) > 0 {
			m.descMatchIdx = (m.descMatchIdx - 1 + len(m.descMatches)) % len(m.descMatches)
			m.descCursor = m.descMatches[m.descMatchIdx]
			m.ensureDescCursorVisible()
		}
		return m, nil
	case "j", "down":
		if m.descCursor < len(m.descRawLines)-1 {
			m.descCursor++
			m.ensureDescCursorVisible()
		}
		return m, nil
	case "k", "up":
		if m.descCursor > 0 {
			m.descCursor--
			m.ensureDescCursorVisible()
		}
		return m, nil
	case "ctrl+d", "pgdown":
		step := max(1, m.descBodyHeight()/2)
		m.descCursor = min(max(0, len(m.descRawLines)-1), m.descCursor+step)
		m.ensureDescCursorVisible()
		return m, nil
	case "ctrl+u", "pgup":
		step := max(1, m.descBodyHeight()/2)
		m.descCursor = max(0, m.descCursor-step)
		m.ensureDescCursorVisible()
		return m, nil
	case "g", "home":
		m.descCursor = 0
		m.ensureDescCursorVisible()
		return m, nil
	case "G", "end":
		if len(m.descRawLines) > 0 {
			m.descCursor = len(m.descRawLines) - 1
			m.ensureDescCursorVisible()
		}
		return m, nil
	case "y":
		label, val := ExtractYAMLValue(m.descRawLines, m.descCursor)
		if val == "" {
			return m, nil
		}
		return m, tea.Batch(tea.SetClipboard(val), m.setToast("Copied "+label, false))
	case "Y":
		if m.descRawYAML != "" {
			return m, tea.Batch(tea.SetClipboard(m.descRawYAML), m.setToast("Copied full YAML to clipboard", false))
		}
		return m, nil
	}
	return m, nil
}

func (m Model) handleLogsKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		m.mode = modeBrowse
		m.logPollSeq++
		return m, nil
	case " ":
		m.logPaused = !m.logPaused
		if !m.logPaused {
			return m, m.fetchLogs(m.logPollSeq)
		}
		return m, nil
	case "r":
		return m, m.fetchLogs(m.logPollSeq)
	case "g":
		m.logVP.GotoTop()
		return m, nil
	case "G":
		m.logVP.GotoBottom()
		return m, nil
	}
	var cmd tea.Cmd
	m.logVP, cmd = m.logVP.Update(msg)
	return m, cmd
}

func (m *Model) renderLogEntries() {
	if len(m.logEntries) == 0 {
		m.logVP.SetContent(m.th.metaText.Render("No matching log entries found for:\n  " + m.logFilter))
		return
	}
	lines := make([]string, len(m.logEntries))
	for i, e := range m.logEntries {
		ts := m.th.metaText.Render(logs.ShortTimestamp(e.Timestamp))
		sev := m.th.statusStyle(logs.SeverityTone(e.Severity)).Bold(true).Render(PadCell(e.Severity, 7))
		res := m.th.fieldKey.Render(e.Resource)
		lines[i] = fmt.Sprintf("%s %s %s  %s", ts, sev, res, e.Message)
	}
	m.logVP.SetContent(strings.Join(lines, "\n"))
}

func (m *Model) filterProjects() {
	q := strings.ToLower(strings.TrimSpace(m.projInput.Value()))
	if q == "" {
		m.projFiltered = m.projects
	} else {
		var out []auth.ProjectInfo
		for _, p := range m.projects {
			hay := strings.ToLower(p.ID + " " + p.Name + " " + p.ConfigName)
			if strings.Contains(hay, q) {
				out = append(out, p)
			}
		}
		m.projFiltered = out
	}
	if m.projCursor >= len(m.projFiltered) {
		m.projCursor = max(0, len(m.projFiltered)-1)
	}
}

func (m Model) handleProjectsKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.projInput.Blur()
		m.mode = modeBrowse
		return m, nil
	case "down", "ctrl+n":
		if m.projCursor < len(m.projFiltered)-1 {
			m.projCursor++
		}
		return m, nil
	case "up", "ctrl+p":
		if m.projCursor > 0 {
			m.projCursor--
		}
		return m, nil
	case "enter":
		if len(m.projFiltered) == 0 {
			return m, nil
		}
		chosen := m.projFiltered[m.projCursor]
		m.scope.Project = chosen.ID
		if chosen.ConfigName != "" {
			for _, cfg := range m.configs {
				if cfg.Name == chosen.ConfigName {
					m.scope.ConfigName = cfg.Name
					m.scope.Account = cfg.Account
					m.scope.Region = cfg.Region
					m.scope.Zone = cfg.Zone
					m.scope.ImpersonateSA = cfg.ImpersonateSA
					break
				}
			}
		}
		if m.factory != nil {
			m.factory.Reset()
		}
		m.paths = make(map[string]string)
		m.filterInput.Reset()
		m.cursor = 0
		m.tableOffset = 0
		m.projInput.Blur()
		m.mode = modeBrowse
		return m, tea.Batch(m.setToast("Switched project to "+chosen.ID, false), m.fetchActive(true))
	}
	var cmd tea.Cmd
	m.projInput, cmd = m.projInput.Update(msg)
	m.filterProjects()
	return m, cmd
}

func (m Model) handleConfirmKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.pendingAction == nil {
		m.mode = modeBrowse
		return m, nil
	}
	act := *m.pendingAction
	item := m.pendingItem

	if msg.String() == "esc" {
		m.pendingAction = nil
		m.confirmIn.Blur()
		m.mode = modeBrowse
		return m, nil
	}

	if act.Kind == resource.ActionMutate {
		switch msg.String() {
		case "y", "enter":
			m.pendingAction = nil
			m.mode = modeBrowse
			return m.executeAction(act, item)
		case "n":
			m.pendingAction = nil
			m.mode = modeBrowse
			return m, nil
		}
		return m, nil
	}

	// ActionDestructive: require exact resource name match.
	if msg.String() == "enter" {
		if strings.TrimSpace(m.confirmIn.Value()) != item.Name {
			return m, m.setToast("Type exact name `"+item.Name+"` to confirm", true)
		}
		m.pendingAction = nil
		m.confirmIn.Blur()
		m.mode = modeBrowse
		return m.executeAction(act, item)
	}
	var cmd tea.Cmd
	m.confirmIn, cmd = m.confirmIn.Update(msg)
	return m, cmd
}

// --- View Rendering ---

func (m Model) View() tea.View {
	var body string
	switch m.mode {
	case modeDescribe:
		body = m.viewDescribe()
	case modeLogs:
		body = m.viewLogs()
	case modeProjects:
		body = m.viewCenteredModal(m.viewProjectsModal())
	case modeConfirm:
		body = m.viewCenteredModal(m.viewConfirmModal())
	case modeHelp:
		body = m.viewCenteredModal(m.viewHelpModal())
	default:
		body = m.viewMain()
	}

	v := tea.NewView(body)
	v.AltScreen = true
	if m.scope.Project != "" {
		v.WindowTitle = "LazyGCP — " + m.scope.Project
	} else {
		v.WindowTitle = "LazyGCP"
	}
	return v
}

func (m Model) layoutMetrics() (bodyH, detailsH, tableH int, showRail bool) {
	showRail = m.width >= 96
	if showRail {
		bodyH = max(12, m.height-1) // 1-line footer
	} else {
		bodyH = max(10, m.height-2) // 1-line compact header + 1-line footer
	}
	if m.showInspector && bodyH >= 18 {
		detailsH = 8
	}
	tableH = max(6, bodyH-detailsH)
	return bodyH, detailsH, tableH, showRail
}

func (m Model) tableBodyHeight() int {
	_, _, tableH, _ := m.layoutMetrics()
	// tableH minus borders(2) + title(1) + col header(1) + sep(1) = 5
	return max(3, tableH-5)
}

func (m Model) viewMain() string {
	bodyH, detailsH, tableH, showRail := m.layoutMetrics()
	footer := m.renderFooter()

	if !showRail {
		compactHdr := m.renderCompactHeader()
		rightCol := m.renderMainColumn(m.width, tableH, detailsH)
		return lipgloss.JoinVertical(lipgloss.Left, compactHdr, rightCol, footer)
	}

	railW := min(30, max(26, m.width/5))
	mainW := max(40, m.width-railW-1)
	leftRail := m.renderLeftRail(railW, bodyH)
	rightCol := m.renderMainColumn(mainW, tableH, detailsH)
	workspace := lipgloss.JoinHorizontal(lipgloss.Top, leftRail, " ", rightCol)
	return lipgloss.JoinVertical(lipgloss.Left, workspace, footer)
}

func (m Model) renderCompactHeader() string {
	var parts []string
	parts = append(parts, m.th.brandBadge.Render("LazyGCP"))
	if m.scope.Demo {
		parts = append(parts, m.th.demoBadge.Render("DEMO"))
	}
	if auth.IsProdProject(m.scope.Project) {
		parts = append(parts, m.th.prodBadge.Render("PROD"))
	}
	if m.scope.ReadOnly {
		parts = append(parts, m.th.roBadge.Render("RO"))
	}
	proj := m.scope.Project
	if proj == "" {
		proj = "(no project)"
	}
	parts = append(parts, m.th.projectName.Render(proj))
	parts = append(parts, m.th.metaText.Render("• "+m.activeProvider().Name()))
	return lipgloss.NewStyle().Padding(0, 1).Render(TruncateCell(strings.Join(parts, " "), max(10, m.width-2)))
}

func (m Model) contextPills() []string {
	var pills []string
	if auth.IsProdProject(m.scope.Project) {
		pills = append(pills, m.th.prodBadge.Render("PROD"))
	}
	if m.scope.ReadOnly {
		pills = append(pills, m.th.roBadge.Render("RO"))
	}
	if m.scope.Demo {
		pills = append(pills, m.th.demoBadge.Render("DEMO"))
	}
	return pills
}

func (m Model) renderLeftRail(railW, bodyH int) string {
	innerW := max(16, railW-4)

	ctxH := 7
	if len(m.contextPills()) > 0 {
		ctxH = 8
	}
	actH := min(11, max(7, bodyH/3))
	svcH := max(5, bodyH-ctxH-actH)
	// Ensure exact vertical sum == bodyH.
	if rem := bodyH - (ctxH + svcH + actH); rem != 0 {
		actH = max(5, actH+rem)
	}

	ctxBox := m.renderContextBox(railW, ctxH, innerW)
	svcBox := m.renderServicesBox(railW, svcH, innerW)
	actBox := m.renderActionsBox(railW, actH, innerW)
	return lipgloss.JoinVertical(lipgloss.Left, ctxBox, svcBox, actBox)
}

func (m Model) renderContextBox(boxW, boxH, innerW int) string {
	brand := m.th.brandBadge.Render("LazyGCP")
	pHint := m.th.keyHint.Render("[p]")
	gap := max(1, innerW-lipgloss.Width(brand)-lipgloss.Width(pHint))
	line1 := brand + strings.Repeat(" ", gap) + pHint

	proj := m.scope.Project
	if proj == "" {
		proj = "(no project)"
	}
	projStyle := m.th.projectName
	if auth.IsProdProject(m.scope.Project) {
		projStyle = lipgloss.NewStyle().Bold(true).Foreground(m.th.err)
	}
	projLine := projStyle.Render(TruncateCell(proj, innerW))

	kv := func(k, v string) string {
		if v == "" {
			v = "-"
		}
		return m.th.fieldKey.Render(PadCell(k, 5)) + " " + m.th.metaText.Render(TruncateCell(v, max(6, innerW-6)))
	}
	lines := []string{line1}
	if pills := m.contextPills(); len(pills) > 0 {
		lines = append(lines, strings.Join(pills, " "))
	}
	lines = append(lines,
		projLine,
		kv("cfg", m.scope.ConfigName),
		kv("reg", m.scope.Region),
		kv("acct", m.scope.Account),
	)

	style := m.th.pane
	if auth.IsProdProject(m.scope.Project) {
		style = style.BorderForeground(m.th.err)
	}
	return style.Width(boxW).Height(boxH).Padding(0, 1).Render(strings.Join(lines, "\n"))
}

func (m Model) renderServicesBox(boxW, boxH, innerW int) string {
	maxLines := max(2, boxH-2)
	lines := []string{m.th.tableHeader.Render("SERVICES")}
	for i, p := range m.providers {
		if len(lines) >= maxLines {
			break
		}
		countStr := ""
		if i == m.activeIdx {
			countStr = fmt.Sprintf("%d", len(m.filtered))
		} else if ce, ok := m.cache[m.cacheKey(p.ID(), m.paths[p.ID()])]; ok {
			countStr = fmt.Sprintf("%d", len(ce.items))
		}

		numPrefix := fmt.Sprintf("%d ", i+1)
		nameBudget := max(6, innerW-2-len(numPrefix)-len(countStr)-1)
		label := numPrefix + TruncateCell(p.Name(), nameBudget)
		pad := max(1, innerW-2-lipgloss.Width(label)-len(countStr))
		rowText := label + strings.Repeat(" ", pad) + countStr

		if i == m.activeIdx {
			marker := lipgloss.NewStyle().Foreground(m.th.accent).Bold(true).Render("▌ ")
			lines = append(lines, marker+m.th.rowSelected.Foreground(m.th.accent).Render(PadCell(rowText, innerW-2)))
		} else {
			lines = append(lines, "  "+m.th.metaText.Render(PadCell(rowText, innerW-2)))
		}
	}
	return m.th.pane.Width(boxW).Height(boxH).Padding(0, 1).Render(strings.Join(lines, "\n"))
}

func (m Model) renderActionsBox(boxW, boxH, innerW int) string {
	maxLines := max(2, boxH-2)
	lines := []string{m.th.tableHeader.Render("ACTIONS")}

	item, ok := m.selectedItem()
	if !ok {
		lines = append(lines, m.th.metaText.Render("No selection"))
		return m.th.pane.Width(boxW).Height(boxH).Padding(0, 1).Render(strings.Join(lines, "\n"))
	}

	addAction := func(key, label string, danger bool) {
		if len(lines) >= maxLines {
			return
		}
		ks := m.th.actionKey
		if danger {
			ks = m.th.actionDanger
		}
		badge := "[" + key + "]"
		lines = append(lines, ks.Render(badge)+" "+m.th.fieldVal.Render(TruncateCell(label, max(6, innerW-len(badge)-1))))
	}

	if item.IsContainer {
		addAction("↵", "Open "+item.Name, false)
	}
	addAction("d", "Describe YAML", false)
	if item.LogFilter != "" {
		addAction("l", "Tail logs", false)
	}
	if len(item.GcloudCmd) > 0 {
		addAction("y", "Copy gcloud cmd", false)
	}
	for _, act := range m.activeProvider().Actions(m.scope, item) {
		addAction(act.Key, act.Label, act.Kind == resource.ActionDestructive)
	}

	return m.th.pane.Width(boxW).Height(boxH).Padding(0, 1).Render(strings.Join(lines, "\n"))
}

func (m Model) renderMainColumn(mainW, tableH, detailsH int) string {
	tableInnerW := max(20, mainW-4)
	tableView := m.renderTable(tableInnerW, max(3, tableH-5))
	tableStyle := m.th.paneFocused
	tableBox := tableStyle.Width(mainW).Height(tableH).Padding(0, 1).Render(tableView)

	if detailsH <= 0 {
		return tableBox
	}
	detailsInnerW := max(20, mainW-4)
	detailsView := m.renderDetailsDrawer(detailsInnerW, max(3, detailsH-2))
	detailsBox := m.th.pane.Width(mainW).Height(detailsH).Padding(0, 1).Render(detailsView)
	return lipgloss.JoinVertical(lipgloss.Left, tableBox, detailsBox)
}

func (m Model) renderTable(width, bodyRows int) string {
	// Line 1: Integrated pane title + count/position + inline filter/palette input
	titleLeft := m.th.sectionTitle.Render(strings.ToUpper(m.activeProvider().Name()))
	if len(m.filtered) > 0 {
		titleLeft += " " + m.th.metaText.Render(fmt.Sprintf("(%d/%d)", m.cursor+1, len(m.filtered)))
	} else {
		titleLeft += " " + m.th.metaText.Render("(0)")
	}
	if p := m.activePath(); p != "" {
		crumb := p
		if nav, ok := m.activeProvider().(resource.PathNavigator); ok {
			crumb = nav.FormatPath(p)
		}
		titleLeft += "  " + m.th.envBadge.Render(crumb)
	}

	titleLine := TruncateCell(titleLeft, width)

	cols := m.activeProvider().Columns(m.activePath())
	widths := ComputeColumnWidths(cols, width-2) // reserve 2 cols for left selection marker

	hdrCells := make([]string, len(cols))
	for i, c := range cols {
		hdrCells[i] = m.th.tableHeader.Render(PadCell(c.Title, widths[i]))
	}
	header := "  " + strings.Join(hdrCells, "  ")
	sep := lipgloss.NewStyle().Foreground(m.th.border).Render(strings.Repeat("─", width))

	if m.loading && len(m.items) == 0 {
		return titleLine + "\n" + header + "\n" + sep + "\n\n  " + m.spin.View() + " Loading " + m.activeProvider().Name() + "..."
	}
	if m.loadErr != nil && len(m.items) == 0 {
		return titleLine + "\n" + header + "\n" + sep + "\n\n  " + m.th.toastErr.Render("Error: "+m.loadErr.Error()) +
			"\n  " + m.th.metaText.Render("Press `r` to retry or `p` to switch project.")
	}
	if len(m.filtered) == 0 {
		msg := "No resources found."
		if m.filterInput.Value() != "" {
			msg = fmt.Sprintf("No matches for %q (press Esc to clear filter).", m.filterInput.Value())
		}
		return titleLine + "\n" + header + "\n" + sep + "\n\n  " + m.th.metaText.Render(msg)
	}

	rows := make([]string, 0, bodyRows+3)
	rows = append(rows, titleLine, header, sep)

	end := min(len(m.filtered), m.tableOffset+bodyRows)
	statusColIdx := len(cols) - 1
	for i := m.tableOffset; i < end; i++ {
		it := m.filtered[i]
		selected := i == m.cursor
		cells := make([]string, len(cols))
		for c := range cols {
			val := "-"
			if c < len(it.Columns) {
				val = it.Columns[c]
			}
			if c == statusColIdx && it.Status != "" && val == it.Status {
				dot := m.th.statusDot(it.StatusTone)
				padded := PadCell(dot+" "+val, widths[c])
				cells[c] = m.th.statusStyle(it.StatusTone).Render(padded)
			} else {
				cells[c] = PadCell(val, widths[c])
			}
		}
		line := strings.Join(cells, "  ")
		if selected {
			marker := lipgloss.NewStyle().Foreground(m.th.accent).Bold(true).Render("▌ ")
			rows = append(rows, marker+m.th.rowSelected.Render(line))
		} else {
			rows = append(rows, "  "+m.th.rowNormal.Render(line))
		}
	}
	return strings.Join(rows, "\n")
}

func (m Model) renderDetailsDrawer(width, maxLines int) string {
	item, ok := m.selectedItem()
	if !ok {
		return m.th.metaText.Render("Select a resource to inspect details.")
	}

	var lines []string
	// Line 1: Resource name + status badge
	statusBadge := ""
	if item.Status != "" {
		statusBadge = "  " + m.th.statusStyle(item.StatusTone).Render(m.th.statusDot(item.StatusTone)+" "+item.Status)
	}
	title := m.th.sectionTitle.Render(TruncateCell(item.Name, max(12, width-lipgloss.Width(statusBadge)))) + statusBadge
	lines = append(lines, title)

	// Lines 2..(maxLines-1): Wide 2-column metadata grid so long URLs/revisions stay readable
	gridRows := max(1, maxLines-2)
	if len(item.GcloudCmd) == 0 {
		gridRows = max(1, maxLines-1)
	}
	twoCol := width >= 68 && len(item.Summary) > gridRows
	keyW := 11

	if !twoCol {
		valW := max(10, width-keyW-1)
		for i := 0; i < len(item.Summary) && i < gridRows; i++ {
			f := item.Summary[i]
			lines = append(lines, m.th.fieldKey.Render(PadCell(f.Key, keyW))+" "+m.th.fieldVal.Render(TruncateCell(f.Value, valW)))
		}
	} else {
		colW := (width - 3) / 2
		valW := max(8, colW-keyW-1)
		for r := range gridRows {
			leftIdx := r * 2
			rightIdx := r*2 + 1
			if leftIdx >= len(item.Summary) {
				break
			}
			lf := item.Summary[leftIdx]
			leftCell := m.th.fieldKey.Render(PadCell(lf.Key, keyW)) + " " + m.th.fieldVal.Render(PadCell(lf.Value, valW))
			if rightIdx < len(item.Summary) {
				rf := item.Summary[rightIdx]
				rightCell := m.th.fieldKey.Render(PadCell(rf.Key, keyW)) + " " + m.th.fieldVal.Render(TruncateCell(rf.Value, valW))
				lines = append(lines, leftCell+"   "+rightCell)
			} else {
				lines = append(lines, leftCell)
			}
		}
	}

	if len(item.GcloudCmd) > 0 && len(lines) < maxLines {
		cmdStr := "$ " + resource.FormatCommand(item.GcloudCmd)
		lines = append(lines, m.th.cmdPreview.Render(TruncateCell(cmdStr, width)))
	}

	if len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	return strings.Join(lines, "\n")
}

func (m Model) renderFooter() string {
	if m.mode == modeFilter {
		left := m.filterInput.View()
		hints := fmt.Sprintf("%s apply  %s clear", m.th.keyHint.Render("Enter"), m.th.keyHint.Render("Esc"))
		return m.renderFooterRow(left, hints)
	}
	if m.mode == modePalette {
		left := m.paletteIn.View()
		hints := fmt.Sprintf("%s run  %s cancel", m.th.keyHint.Render("Enter"), m.th.keyHint.Render("Esc"))
		return m.renderFooterRow(left, hints)
	}

	var left string
	switch {
	case m.toastText != "":
		if m.toastErr {
			left = m.th.toastErr.Render("✖ " + m.toastText)
		} else {
			left = m.th.toastOK.Render("✓ " + m.toastText)
		}
	case m.loading:
		left = m.spin.View() + " " + m.th.metaText.Render("syncing...")
	case !m.lastSynced.IsZero():
		ago := time.Since(m.lastSynced).Truncate(time.Second)
		left = m.th.statusStyle(resource.ToneOK).Render("●") + " " + m.th.metaText.Render(fmt.Sprintf("synced %s ago", ago))
	default:
		left = m.th.metaText.Render("ready")
	}

	if q := m.filterInput.Value(); q != "" {
		left += "   " + m.th.envBadge.Render("/ "+q) + " " + m.th.metaText.Render("(Esc clear)")
	}

	hints := fmt.Sprintf("%s palette  %s filter  %s project  %s details  %s refresh  %s help  %s quit",
		m.th.keyHint.Render(":"), m.th.keyHint.Render("/"), m.th.keyHint.Render("p"),
		m.th.keyHint.Render("i"), m.th.keyHint.Render("r"), m.th.keyHint.Render("?"), m.th.keyHint.Render("q"))
	return m.renderFooterRow(left, hints)
}

func (m Model) renderFooterRow(left, right string) string {
	lw := lipgloss.Width(left)
	rw := lipgloss.Width(right)
	if lw+rw+4 > m.width {
		return lipgloss.NewStyle().Padding(0, 1).Render(TruncateCell(left, max(10, m.width-2)))
	}
	gap := max(2, m.width-lw-rw-2)
	return lipgloss.NewStyle().Padding(0, 1).Render(left + strings.Repeat(" ", gap) + right)
}

func (m Model) viewDescribe() string {
	hdr := m.th.brandBadge.Render("DESCRIBE") + "  " + m.th.projectName.Render(m.descTitle)
	hints := fmt.Sprintf("%s search  %s/%s match  %s yank value  %s full YAML  %s back",
		m.th.keyHint.Render("/"), m.th.keyHint.Render("n"), m.th.keyHint.Render("N"),
		m.th.keyHint.Render("y"), m.th.keyHint.Render("Y"), m.th.keyHint.Render("Esc"))
	top := lipgloss.NewStyle().Padding(0, 1).Render(TruncateCell(hdr+"   "+m.th.metaText.Render(hints), max(20, m.width-2)))

	innerW := max(20, m.width-4)
	rows := m.descBodyHeight()
	var content string
	switch {
	case m.descLoading:
		content = m.spin.View() + " " + m.th.metaText.Render("Loading resource details...")
	case m.descErr != nil:
		content = m.th.toastErr.Render("Error loading details: " + m.descErr.Error())
	case len(m.descRawLines) == 0:
		content = m.th.metaText.Render("(empty)")
	default:
		matchSet := make(map[int]struct{}, len(m.descMatches))
		for _, idx := range m.descMatches {
			matchSet[idx] = struct{}{}
		}
		numW := max(3, len(fmt.Sprintf("%d", len(m.descRawLines))))
		end := min(len(m.descRawLines), m.descOffset+rows)
		rendered := make([]string, 0, end-m.descOffset)
		textW := max(10, innerW-numW-4)
		for i := m.descOffset; i < end; i++ {
			numStr := fmt.Sprintf("%*d", numW, i+1)
			_, isMatch := matchSet[i]
			selected := i == m.descCursor

			gutter := "  "
			if selected {
				gutter = m.th.actionKey.Render("▌ ")
			} else if isMatch {
				gutter = m.th.statusStyle(resource.ToneWarn).Render("● ")
			}

			numStyled := m.th.metaText.Render(numStr)
			if isMatch {
				numStyled = m.th.statusStyle(resource.ToneWarn).Bold(true).Render(numStr)
			}

			if selected {
				raw := PadCell(m.descRawLines[i], textW)
				rendered = append(rendered, gutter+numStyled+" "+m.th.rowSelected.Render(raw))
			} else {
				line := m.descRawLines[i]
				if i < len(m.descHiLines) {
					line = m.descHiLines[i]
				}
				rendered = append(rendered, gutter+numStyled+" "+TruncateCell(line, textW))
			}
		}
		content = strings.Join(rendered, "\n")
	}

	box := m.th.paneFocused.Width(max(24, m.width)).Height(max(6, m.height-2)).Padding(0, 1).Render(content)

	var botLeft string
	if m.descSearching {
		botLeft = m.descSearchIn.View()
	} else {
		pos := fmt.Sprintf("line %d/%d", min(len(m.descRawLines), m.descCursor+1), len(m.descRawLines))
		if q := m.descSearchIn.Value(); q != "" {
			if len(m.descMatches) > 0 {
				pos += fmt.Sprintf("  •  /%s [%d/%d]", q, m.descMatchIdx+1, len(m.descMatches))
			} else {
				pos += fmt.Sprintf("  •  /%s [0 matches]", q)
			}
		}
		botLeft = m.th.metaText.Render(pos)
	}
	if m.toastText != "" {
		toast := m.th.toastOK.Render("✓ " + m.toastText)
		if m.toastErr {
			toast = m.th.toastErr.Render("✖ " + m.toastText)
		}
		botLeft += "   " + toast
	}
	bot := lipgloss.NewStyle().Padding(0, 1).Render(TruncateCell(botLeft, max(20, m.width-2)))
	return lipgloss.JoinVertical(lipgloss.Left, top, box, bot)
}

func (m Model) viewLogs() string {
	state := m.th.statusStyle(resource.ToneOK).Render("● LIVE")
	if m.logPaused {
		state = m.th.statusStyle(resource.ToneWarn).Render("❚❚ PAUSED")
	} else if m.logLoading {
		state = m.spin.View() + " " + m.th.metaText.Render("polling")
	}
	hdr := m.th.brandBadge.Render("LOGS") + "  " + m.th.projectName.Render(m.logTitle) + "  " + state
	sub := m.th.metaText.Render("filter: " + TruncateCell(m.logFilter, max(20, m.width-14)))
	top := lipgloss.NewStyle().Padding(0, 1).Render(hdr + "\n" + sub)

	content := m.logVP.View()
	if m.logErr != nil {
		content = m.th.toastErr.Render("Log query failed: " + m.logErr.Error())
	}
	box := m.th.paneFocused.Width(max(24, m.width)).Height(max(6, m.height-3)).Padding(0, 1).Render(content)
	hints := fmt.Sprintf("%s pause/resume  %s refresh  %s bottom  %s back", m.th.keyHint.Render("Space"), m.th.keyHint.Render("r"), m.th.keyHint.Render("G"), m.th.keyHint.Render("Esc"))
	bot := lipgloss.NewStyle().Padding(0, 1).Render(m.th.metaText.Render(hints))
	return lipgloss.JoinVertical(lipgloss.Left, top, box, bot)
}

func (m Model) viewCenteredModal(modal string) string {
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, modal)
}

func (m Model) viewProjectsModal() string {
	var lines []string
	lines = append(lines, m.th.sectionTitle.Render("Switch GCP Project / gcloud Config"))
	lines = append(lines, m.projInput.View())
	lines = append(lines, lipgloss.NewStyle().Foreground(m.th.border).Render(strings.Repeat("─", 56)))

	switch {
	case m.projLoading:
		lines = append(lines, m.spin.View()+" Loading projects...")
	case m.projErr != nil && len(m.projFiltered) == 0:
		lines = append(lines, m.th.toastErr.Render(m.projErr.Error()))
	case len(m.projFiltered) == 0:
		lines = append(lines, m.th.metaText.Render("No matching projects."))
	default:
		limit := min(len(m.projFiltered), 12)
		start := 0
		if m.projCursor >= limit {
			start = m.projCursor - limit + 1
		}
		end := min(len(m.projFiltered), start+limit)
		for i := start; i < end; i++ {
			p := m.projFiltered[i]
			badge := ""
			if auth.IsProdProject(p.ID) {
				badge += " " + m.th.prodBadge.Render("PROD")
			}
			if p.ConfigName != "" {
				badge += " " + m.th.metaText.Render("[cfg:"+p.ConfigName+"]")
			}
			row := PadCell(p.ID, 30) + badge
			if i == m.projCursor {
				lines = append(lines, m.th.actionKey.Render("▌ ")+m.th.rowSelected.Render(row))
			} else {
				lines = append(lines, "  "+row)
			}
		}
	}
	lines = append(lines, "")
	lines = append(lines, m.th.metaText.Render("↑/↓ select   Enter switch   Esc cancel"))
	return m.th.modalBox.Width(64).Render(strings.Join(lines, "\n"))
}

func (m Model) viewConfirmModal() string {
	if m.pendingAction == nil {
		return ""
	}
	act := *m.pendingAction
	item := m.pendingItem

	var lines []string
	if act.Kind == resource.ActionDestructive {
		lines = append(lines, m.th.actionDanger.Render("⚠ Confirm Destructive Action"))
	} else {
		lines = append(lines, m.th.sectionTitle.Render("Confirm Action"))
	}
	if auth.IsProdProject(m.scope.Project) {
		lines = append(lines, m.th.prodBadge.Render("PRODUCTION PROJECT: "+m.scope.Project))
	}
	lines = append(lines, "")
	lines = append(lines, fmt.Sprintf("%s: %s", m.th.fieldKey.Render("Action"), m.th.projectName.Render(act.Label)))
	lines = append(lines, fmt.Sprintf("%s: %s", m.th.fieldKey.Render("Target"), m.th.projectName.Render(item.Name)))
	if act.GcloudCmd != nil {
		cmdStr := resource.FormatCommand(act.GcloudCmd(m.scope, item))
		lines = append(lines, "")
		lines = append(lines, m.th.metaText.Render("Equivalent command:"))
		lines = append(lines, m.th.cmdPreview.Render("$ "+TruncateCell(cmdStr, 60)))
	}
	lines = append(lines, "")
	if act.Kind == resource.ActionDestructive {
		lines = append(lines, m.th.metaText.Render("Type `"+item.Name+"` and press Enter to execute:"))
		lines = append(lines, m.confirmIn.View())
		if m.toastErr && m.toastText != "" {
			lines = append(lines, m.th.toastErr.Render(m.toastText))
		}
	} else {
		lines = append(lines, m.th.metaText.Render("Press y/Enter to proceed, or n/Esc to cancel."))
	}

	box := m.th.modalBox
	if act.Kind == resource.ActionDestructive {
		box = m.th.modalDanger
	}
	return box.Width(68).Render(strings.Join(lines, "\n"))
}

func (m Model) viewHelpModal() string {
	rows := [][2]string{
		{"j / k / ↑ / ↓", "Move cursor"},
		{"g / G / Ctrl+u / Ctrl+d", "Jump top / bottom / half-page"},
		{"Tab / Shift+Tab / 1-7", "Switch GCP service"},
		{"Enter / Backspace", "Drill into container (GCS, Run Jobs) or describe"},
		{"/", "Filter current table"},
		{":", "Command palette (:gce, :run, :jobs, :build, :gcs, :gke, :logs, :proj, :ro, :q)"},
		{"p", "Switch GCP project / gcloud config"},
		{"d", "Full-screen YAML describe (/ search, n/N next, y value, Y all)"},
		{"l", "Live scoped Cloud Logging tail"},
		{"y", "Copy equivalent gcloud command"},
		{"i", "Toggle bottom details drawer"},
		{"r", "Force refresh active view"},
		{"q / Ctrl+c", "Quit"},
	}
	var lines []string
	lines = append(lines, m.th.sectionTitle.Render("LazyGCP Keybindings"))
	lines = append(lines, "")
	for _, r := range rows {
		lines = append(lines, m.th.actionKey.Render(PadCell(r[0], 24))+" "+m.th.fieldVal.Render(r[1]))
	}
	lines = append(lines, "")
	lines = append(lines, m.th.metaText.Render("Press Esc or ? to close"))
	return m.th.modalBox.Width(72).Render(strings.Join(lines, "\n"))
}
