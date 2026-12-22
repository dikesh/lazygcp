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
	"github.com/dikesh/lazygcp/internal/services/storage"
)

type viewMode int

const (
	modeBrowse viewMode = iota
	modeFilter
	modePalette
	modeDescribe
	modeLogs
	modeProjects
	modeCopy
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
	copyInput   textinput.Model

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

	// Copy value picker modal state
	copyTitle    string
	copyAll      []resource.Field
	copyFiltered []resource.Field
	copyCursor   int
	copyReveal   bool

	// Live log viewer state
	logVP       viewport.Model
	logTitle    string
	logFilter   string
	logEntries  []logs.Entry
	logLoading  bool
	logPaused   bool
	logErr      error
	logPollSeq  int

	// Project switcher state
	projects       []auth.ProjectInfo
	projFiltered   []auth.ProjectInfo
	projCursor     int
	projLoading    bool
	projErr        error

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
	pi.Placeholder = "gce, run, gcs, gke, logs, proj, ro, q"
	pi.CharLimit = 48

	ci := textinput.New()
	ci.Prompt = "> "
	ci.Placeholder = "type resource name to confirm"
	ci.CharLimit = 128

	pri := textinput.New()
	pri.Prompt = "/ "
	pri.Placeholder = "search projects or gcloud configs..."
	pri.CharLimit = 80

	cpi := textinput.New()
	cpi.Prompt = "/ "
	cpi.Placeholder = "filter fields (name, url, env:, ip...)"
	cpi.CharLimit = 80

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
		copyInput:     cpi,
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
	m.filterInput.SetWidth(22)
	m.paletteIn.SetWidth(min(50, max(20, m.width-12)))
	m.confirmIn.SetWidth(min(50, max(20, m.width-16)))
	m.projInput.SetWidth(min(54, max(24, m.width-16)))
	m.copyInput.SetWidth(min(60, max(24, m.width-16)))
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
	case modeCopy:
		return m.handleCopyKey(msg)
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
		idx := int(msg.String()[0]-'1')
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
	case "c":
		item, ok := m.selectedItem()
		if !ok {
			return m, nil
		}
		m.copyTitle = item.Name
		m.copyAll = resource.CollectCopyFields(item)
		m.copyReveal = false
		m.copyInput.Reset()
		m.copyCursor = 0
		m.filterCopyFields()
		m.mode = modeCopy
		return m, m.copyInput.Focus()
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
	id := m.activeProvider().ID()
	m.paths[id] = storage.ParentPath(m.paths[id])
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
		toast := fmt.Sprintf("Copied %s", label)
		if !resource.IsSensitiveKey(label) && !strings.Contains(val, "\n") {
			toast = fmt.Sprintf("Copied %s: %s", label, TruncateCell(val, 40))
		}
		return m, tea.Batch(tea.SetClipboard(val), m.setToast(toast, false))
	case "Y":
		if m.descRawYAML != "" {
			return m, tea.Batch(tea.SetClipboard(m.descRawYAML), m.setToast("Copied full YAML to clipboard", false))
		}
		return m, nil
	}
	return m, nil
}

func (m *Model) filterCopyFields() {
	q := strings.ToLower(strings.TrimSpace(m.copyInput.Value()))
	if q == "" {
		m.copyFiltered = m.copyAll
	} else {
		tokens := strings.Fields(q)
		var out []resource.Field
		for _, f := range m.copyAll {
			// For sensitive fields, only match against Key unless revealed.
			hay := strings.ToLower(f.Key)
			if !f.Sensitive || m.copyReveal {
				hay += " " + strings.ToLower(f.Value)
			}
			ok := true
			for _, tok := range tokens {
				if !strings.Contains(hay, tok) {
					ok = false
					break
				}
			}
			if ok {
				out = append(out, f)
			}
		}
		m.copyFiltered = out
	}
	if m.copyCursor >= len(m.copyFiltered) {
		m.copyCursor = max(0, len(m.copyFiltered)-1)
	}
}

func (m Model) handleCopyKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.copyInput.Blur()
		m.mode = modeBrowse
		return m, nil
	case "down", "ctrl+n":
		if m.copyCursor < len(m.copyFiltered)-1 {
			m.copyCursor++
		}
		return m, nil
	case "up", "ctrl+p":
		if m.copyCursor > 0 {
			m.copyCursor--
		}
		return m, nil
	case "ctrl+r":
		m.copyReveal = !m.copyReveal
		m.filterCopyFields()
		return m, nil
	case "enter":
		if len(m.copyFiltered) == 0 {
			return m, nil
		}
		chosen := m.copyFiltered[m.copyCursor]
		m.copyInput.Blur()
		m.mode = modeBrowse
		toast := fmt.Sprintf("Copied %s", chosen.Key)
		if !chosen.Sensitive {
			toast = fmt.Sprintf("Copied %s: %s", chosen.Key, TruncateCell(chosen.Value, 44))
		}
		return m, tea.Batch(tea.SetClipboard(chosen.Value), m.setToast(toast, false))
	}
	var cmd tea.Cmd
	m.copyInput, cmd = m.copyInput.Update(msg)
	m.filterCopyFields()
	return m, cmd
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
	case modeCopy:
		body = m.viewCenteredModal(m.viewCopyModal())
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

func (m Model) viewMain() string {
	header := m.renderHeader()
	tabs := m.renderTabs()
	mainPane := m.renderSplitPanes()
	footer := m.renderFooter()
	return lipgloss.JoinVertical(lipgloss.Left, header, tabs, mainPane, footer)
}

func (m Model) renderHeader() string {
	var badges []string
	badges = append(badges, m.th.brandBadge.Render("LazyGCP"))
	if m.scope.Demo {
		badges = append(badges, m.th.demoBadge.Render("DEMO"))
	}
	if auth.IsProdProject(m.scope.Project) {
		badges = append(badges, m.th.prodBadge.Render("PROD"))
	}
	if m.scope.ReadOnly {
		badges = append(badges, m.th.roBadge.Render("READ-ONLY"))
	}

	proj := m.scope.Project
	if proj == "" {
		proj = "(no project — press p)"
	}
	leftTop := strings.Join(badges, " ") + "  " + m.th.projectName.Render(proj)

	metaParts := []string{}
	if m.scope.ConfigName != "" {
		metaParts = append(metaParts, "cfg:"+m.scope.ConfigName)
	}
	if m.scope.Account != "" {
		metaParts = append(metaParts, "acct:"+m.scope.Account)
	}
	if m.scope.Region != "" {
		metaParts = append(metaParts, "region:"+m.scope.Region)
	}
	leftBot := m.th.metaText.Render(strings.Join(metaParts, "   "))

	leftBlock := leftTop + "\n" + leftBot

	hint1 := fmt.Sprintf("%s service  %s filter  %s project  %s copy val", m.th.keyHint.Render(":"), m.th.keyHint.Render("/"), m.th.keyHint.Render("p"), m.th.keyHint.Render("c"))
	hint2 := fmt.Sprintf("%s describe %s logs    %s copy cmd %s help", m.th.keyHint.Render("d"), m.th.keyHint.Render("l"), m.th.keyHint.Render("y"), m.th.keyHint.Render("?"))
	rightBlock := lipgloss.NewStyle().Align(lipgloss.Right).Render(hint1 + "\n" + hint2)

	gap := max(2, m.width-lipgloss.Width(leftBlock)-lipgloss.Width(rightBlock)-2)
	if m.width < 95 {
		return lipgloss.NewStyle().Padding(0, 1).Render(leftBlock)
	}
	row := lipgloss.JoinHorizontal(lipgloss.Top, leftBlock, strings.Repeat(" ", gap), rightBlock)
	return lipgloss.NewStyle().Padding(0, 1).Render(row)
}

func (m Model) renderTabs() string {
	var parts []string
	for i, p := range m.providers {
		label := fmt.Sprintf("%d:%s", i+1, p.Name())
		if i == m.activeIdx {
			label = fmt.Sprintf("%s (%d)", label, len(m.filtered))
			parts = append(parts, m.th.tabActive.Render(label))
		} else {
			parts = append(parts, m.th.tabInactive.Render(label))
		}
	}
	left := strings.Join(parts, " ")
	if p := m.activePath(); p != "" {
		left += "  " + m.th.metaText.Render("gs://"+p)
	}

	var right string
	switch m.mode {
	case modeFilter:
		right = m.th.paneFocused.Padding(0, 1).BorderTop(false).BorderBottom(false).Render(m.filterInput.View())
	case modePalette:
		right = m.th.paneFocused.Padding(0, 1).BorderTop(false).BorderBottom(false).Render(m.paletteIn.View())
	default:
		if q := m.filterInput.Value(); q != "" {
			right = m.th.envBadge.Render("/ " + q)
		}
	}

	if right == "" {
		return lipgloss.NewStyle().Padding(0, 1).Render(TruncateCell(left, max(10, m.width-2)))
	}
	rw := lipgloss.Width(right)
	availLeft := max(10, m.width-rw-4)
	left = TruncateCell(left, availLeft)
	gap := max(1, m.width-lipgloss.Width(left)-rw-2)
	return lipgloss.NewStyle().Padding(0, 1).Render(left + strings.Repeat(" ", gap) + right)
}

func (m Model) tableBodyHeight() int {
	// header(2) + tabs(1) + pane borders(2) + table header(2) + footer(1) = 8
	return max(3, m.height-8)
}

func (m Model) renderSplitPanes() string {
	// Lipgloss v2 Width/Height include borders and padding.
	paneH := max(6, m.height-4) // total height minus header(2) + tabs(1) + footer(1)
	inspectorVisible := m.showInspector && m.width >= 96

	inspOuterW := 0
	if inspectorVisible {
		inspOuterW = min(40, max(32, m.width/3))
	}
	tableOuterW := m.width - inspOuterW
	if inspectorVisible {
		tableOuterW-- // 1 col spacer
	}

	tableInnerW := max(20, tableOuterW-4) // 2 border + 2 horizontal padding
	tableView := m.renderTable(tableInnerW, max(3, paneH-4))
	tableStyle := m.th.pane
	if m.mode == modeBrowse {
		tableStyle = m.th.paneFocused
	}
	leftPane := tableStyle.Width(max(24, tableOuterW)).Height(paneH).Padding(0, 1).Render(tableView)

	if !inspectorVisible {
		return leftPane
	}
	inspInnerW := max(20, inspOuterW-4)
	inspView := m.renderInspector(inspInnerW, max(3, paneH-2))
	rightPane := m.th.pane.Width(max(24, inspOuterW)).Height(paneH).Padding(0, 1).Render(inspView)
	return lipgloss.JoinHorizontal(lipgloss.Top, leftPane, " ", rightPane)
}

func (m Model) renderTable(width, bodyRows int) string {
	cols := m.activeProvider().Columns(m.activePath())
	widths := ComputeColumnWidths(cols, width-2) // reserve 2 cols for left selection marker

	hdrCells := make([]string, len(cols))
	for i, c := range cols {
		hdrCells[i] = m.th.tableHeader.Render(PadCell(c.Title, widths[i]))
	}
	header := "  " + strings.Join(hdrCells, "  ")
	sep := lipgloss.NewStyle().Foreground(m.th.border).Render(strings.Repeat("─", width))

	if m.loading && len(m.items) == 0 {
		return header + "\n" + sep + "\n\n  " + m.spin.View() + " Loading " + m.activeProvider().Name() + "..."
	}
	if m.loadErr != nil && len(m.items) == 0 {
		return header + "\n" + sep + "\n\n  " + m.th.toastErr.Render("Error: "+m.loadErr.Error()) +
			"\n  " + m.th.metaText.Render("Press `r` to retry or `p` to switch project.")
	}
	if len(m.filtered) == 0 {
		msg := "No resources found."
		if m.filterInput.Value() != "" {
			msg = fmt.Sprintf("No matches for %q (press Esc to clear filter).", m.filterInput.Value())
		}
		return header + "\n" + sep + "\n\n  " + m.th.metaText.Render(msg)
	}

	rows := make([]string, 0, bodyRows+2)
	rows = append(rows, header, sep)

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

func (m Model) renderInspector(width, maxLines int) string {
	item, ok := m.selectedItem()
	if !ok {
		return m.th.metaText.Render("Select a resource to inspect details and actions.")
	}

	var lines []string
	title := TruncateCell(item.Name, width)
	lines = append(lines, m.th.sectionTitle.Render(title))
	if item.Status != "" {
		st := m.th.statusStyle(item.StatusTone).Render(m.th.statusDot(item.StatusTone) + " " + item.Status)
		lines = append(lines, st)
	}
	lines = append(lines, "")

	keyW := 12
	valW := max(8, width-keyW-1)
	for _, f := range item.Summary {
		k := m.th.fieldKey.Render(PadCell(f.Key, keyW))
		v := m.th.fieldVal.Render(TruncateCell(f.Value, valW))
		lines = append(lines, k+" "+v)
	}

	lines = append(lines, "")
	lines = append(lines, lipgloss.NewStyle().Foreground(m.th.border).Render(strings.Repeat("─", width)))
	lines = append(lines, m.th.tableHeader.Render("ACTIONS"))

	if item.IsContainer {
		lines = append(lines, m.th.actionKey.Render("[Enter]")+" Open "+item.Name)
	}
	lines = append(lines, m.th.actionKey.Render("[c]")+" Copy field / value")
	lines = append(lines, m.th.actionKey.Render("[d]")+" Describe YAML")
	if item.LogFilter != "" {
		lines = append(lines, m.th.actionKey.Render("[l]")+" Tail scoped logs")
	}
	if len(item.GcloudCmd) > 0 {
		lines = append(lines, m.th.actionKey.Render("[y]")+" Copy gcloud cmd")
	}
	for _, act := range m.activeProvider().Actions(m.scope, item) {
		ks := m.th.actionKey
		if act.Kind == resource.ActionDestructive {
			ks = m.th.actionDanger
		}
		lines = append(lines, ks.Render("["+act.Key+"]")+" "+TruncateCell(act.Label, max(8, width-5)))
	}

	if len(lines) > maxLines && maxLines > 0 {
		lines = lines[:maxLines]
	}
	return strings.Join(lines, "\n")
}

func (m Model) renderFooter() string {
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

	cmdStr := ""
	if item, ok := m.selectedItem(); ok && len(item.GcloudCmd) > 0 {
		cmdStr = "$ " + resource.FormatCommand(item.GcloudCmd)
	}

	lw := lipgloss.Width(left)
	availRight := max(0, m.width-lw-5)
	if cmdStr == "" || availRight < 16 {
		return lipgloss.NewStyle().Padding(0, 1).Render(left)
	}
	right := m.th.cmdPreview.Render(TruncateCell(cmdStr, availRight))
	gap := max(2, m.width-lw-lipgloss.Width(right)-2)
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

func (m Model) viewCopyModal() string {
	modalW := min(78, max(54, m.width-8))
	innerW := modalW - 6
	keyW := 26
	valW := max(14, innerW-keyW-4)

	var lines []string
	lines = append(lines, m.th.sectionTitle.Render("Copy Value — "+TruncateCell(m.copyTitle, innerW-14)))
	lines = append(lines, m.copyInput.View())
	lines = append(lines, lipgloss.NewStyle().Foreground(m.th.border).Render(strings.Repeat("─", innerW)))

	if len(m.copyFiltered) == 0 {
		lines = append(lines, m.th.metaText.Render("No matching fields."))
	} else {
		limit := min(len(m.copyFiltered), 14)
		start := 0
		if m.copyCursor >= limit {
			start = m.copyCursor - limit + 1
		}
		end := min(len(m.copyFiltered), start+limit)
		for i := start; i < end; i++ {
			f := m.copyFiltered[i]
			displayVal := strings.ReplaceAll(f.Value, "\n", " ")
			if f.Sensitive && !m.copyReveal {
				displayVal = "•••••••• (Ctrl+r reveal)"
			}
			kCol := PadCell(f.Key, keyW)
			vCol := PadCell(displayVal, valW)
			if i == m.copyCursor {
				lines = append(lines, m.th.actionKey.Render("▌ ")+m.th.rowSelected.Render(kCol+"  "+vCol))
			} else {
				vStyled := m.th.fieldVal.Render(vCol)
				if f.Sensitive && !m.copyReveal {
					vStyled = m.th.metaText.Render(vCol)
				}
				lines = append(lines, "  "+m.th.fieldKey.Render(kCol)+"  "+vStyled)
			}
		}
	}
	lines = append(lines, "")
	revealState := "reveal"
	if m.copyReveal {
		revealState = "mask"
	}
	lines = append(lines, m.th.metaText.Render("↑/↓ select   Enter copy raw value   Ctrl+r "+revealState+" secrets   Esc cancel"))
	return m.th.modalBox.Width(modalW).Render(strings.Join(lines, "\n"))
}

func (m Model) viewLogs() string {
	state := m.th.statusStyle(resource.ToneOK).Render("● LIVE")
	if m.logPaused {
		state = m.th.statusStyle(resource.ToneWarn).Render("❚❚ PAUSED")
	} else if m.logLoading {
		state = m.spin.View() + " " + m.th.metaText.Render("polling")
	}
	hdr := m.th.brandBadge.Render("LOGS") + "  " + m.th.projectName.Render(m.logTitle) + "  " + state
	sub := m.th.metaText.Render("filter: "+TruncateCell(m.logFilter, max(20, m.width-14)))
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
		{"Tab / Shift+Tab / 1-5", "Switch GCP service"},
		{"Enter / Backspace", "Drill into container (GCS) or describe"},
		{"/", "Filter current table"},
		{":", "Command palette (:gce, :run, :gcs, :gke, :logs, :proj, :ro, :q)"},
		{"p", "Switch GCP project / gcloud config"},
		{"c", "Copy any field / value (name, URL, IP, Cloud Run env vars...)"},
		{"d", "Full-screen YAML describe (/ search, n/N next, y value, Y all)"},
		{"l", "Live scoped Cloud Logging tail"},
		{"y", "Copy equivalent gcloud command"},
		{"i", "Toggle right inspector pane"},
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
