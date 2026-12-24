package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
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

const (
	cacheTTL    = 60 * time.Second
	tabDebounce = 260 * time.Millisecond
)

var (
	logSeverities = []string{"ALL", "INFO", "WARNING", "ERROR"}
	logWindows    = []struct {
		label string
		dur   time.Duration
	}{
		{"15m", 15 * time.Minute},
		{"1h", time.Hour},
		{"6h", 6 * time.Hour},
		{"24h", 24 * time.Hour},
		{"7d", 7 * 24 * time.Hour},
		{"ALL", 0},
	}
)

const (
	logInputNone = iota
	logInputQuery
	logInputFilter
	logInputRange
)

type cacheEntry struct {
	items     []resource.Item
	fetchedAt time.Time
}

type viewState struct {
	selectedID string
	cursor     int
	offset     int
	filter     string
}

type paletteEntry struct {
	Cmd     string
	Desc    string
	Aliases []string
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

	activeIdx       int
	paths           map[string]string // per-provider drill-down path (e.g. GCS bucket/prefix)
	cache           map[string]cacheEntry
	viewStates      map[string]viewState
	items           []resource.Item
	filtered        []resource.Item
	cursor          int
	tableOffset     int
	loading         bool
	loadErr         error
	lastSynced      time.Time
	fetchSeq        int
	fetchCancel     context.CancelFunc
	watchInterval   time.Duration
	watchSeq        int
	watchRefreshing bool
	showInspector   bool

	mode viewMode

	spin           spinner.Model
	filterInput    textinput.Model
	paletteIn      textinput.Model
	paletteMatches []paletteEntry
	paletteCursor  int
	confirmIn      textinput.Model
	projInput      textinput.Model

	// Describe YAML viewer state (line cursor, search, value yank)
	descSeq        int
	descTitle      string
	descReturnMode viewMode
	descRawYAML    string
	descRawLines   []string
	descHiLines    []string
	descCursor     int
	descOffset     int
	descLoading    bool
	descErr        error
	descSearching  bool
	descSearchIn   textinput.Model
	descMatches    []int
	descMatchIdx   int

	// Interactive Log Explorer state
	logTitle        string
	logBaseFilter   string
	logExtraQuery   string
	logActiveFilter string
	logSevIdx       int
	logWinIdx       int
	logDesc         bool // false = chronological (oldest->newest, default), true = newest-first
	logRange        logs.TimeRange
	logEntries      []logs.Entry
	logFiltered     []int
	logCursor       int
	logOffset       int
	logNextToken    string
	logLoading      bool
	logLoadingMore  bool
	logPaused       bool
	logErr          error
	logPollSeq      int
	logInputMode    int
	logQueryIn      textinput.Model
	logFilterIn     textinput.Model
	logRangeIn      textinput.Model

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
	seq    int
	key    string
	items  []resource.Item
	err    error
	silent bool
}

type debouncedFetchMsg struct {
	seq int
}

type watchTickMsg struct {
	seq int
}

var watchIntervals = []time.Duration{
	15 * time.Second,
	30 * time.Second,
	60 * time.Second,
}

type describeLoadedMsg struct {
	seq   int
	title string
	raw   string
	body  string
	err   error
}

type logsLoadedMsg struct {
	seq    int
	append bool
	page   logs.Page
	err    error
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
	pi.Placeholder = "type service or command..."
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

	lqi := textinput.New()
	lqi.Prompt = "query: "
	lqi.Placeholder = `e.g. "timeout" OR jsonPayload.status>=500`
	lqi.CharLimit = 240

	lfi := textinput.New()
	lfi.Prompt = "/ "
	lfi.Placeholder = "filter loaded logs..."
	lfi.CharLimit = 96

	lri := textinput.New()
	lri.Prompt = fmt.Sprintf("range (%s): ", resource.TimezoneLabel())
	lri.Placeholder = "15:30 .. 15:45  or  2026-12-22 15:30 .. 15:45 (or RFC3339 Z)"
	lri.CharLimit = 80

	return Model{
		th:             th,
		scope:          cfg.Scope,
		configs:        cfg.Configs,
		factory:        cfg.Factory,
		providers:      cfg.Providers,
		logFetch:       cfg.LogFetcher,
		demoProjs:      cfg.DemoProjects,
		width:          120,
		height:         36,
		paths:          make(map[string]string),
		cache:          make(map[string]cacheEntry),
		viewStates:     make(map[string]viewState),
		showInspector:  true,
		descReturnMode: modeBrowse,
		logWinIdx:      1, // default 1h lookback
		spin:           sp,
		filterInput:    fi,
		paletteIn:      pi,
		confirmIn:      ci,
		projInput:      pri,
		descSearchIn:   dsi,
		logQueryIn:     lqi,
		logFilterIn:    lfi,
		logRangeIn:     lri,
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

func (m *Model) saveViewState() {
	if len(m.items) == 0 && m.filterInput.Value() == "" {
		return
	}
	key := m.cacheKey(m.activeProvider().ID(), m.activePath())
	st := viewState{
		cursor: m.cursor,
		offset: m.tableOffset,
		filter: m.filterInput.Value(),
	}
	if item, ok := m.selectedItem(); ok {
		st.selectedID = item.ID
	}
	m.viewStates[key] = st
}

func (m *Model) restoreViewState(key string) {
	st, ok := m.viewStates[key]
	if !ok {
		m.applyFilter()
		return
	}
	m.filterInput.SetValue(st.filter)
	m.filtered = FilterItems(m.items, st.filter)
	if len(m.filtered) == 0 {
		m.cursor = 0
		m.tableOffset = 0
		return
	}
	found := false
	if st.selectedID != "" {
		for i, it := range m.filtered {
			if it.ID == st.selectedID {
				m.cursor = i
				found = true
				break
			}
		}
	}
	if !found {
		m.cursor = min(max(0, st.cursor), len(m.filtered)-1)
	}
	m.tableOffset = max(0, st.offset)
	m.ensureCursorVisible()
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

func (m *Model) stopWatch() {
	m.watchInterval = 0
	m.watchSeq++
	m.watchRefreshing = false
}

func (m *Model) scheduleWatchTick(seq int, d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg {
		return watchTickMsg{seq: seq}
	})
}

func (m *Model) setWatchInterval(d time.Duration) tea.Cmd {
	if d <= 0 {
		m.stopWatch()
		return m.setToast("Watch mode: OFF", false)
	}
	m.watchInterval = d
	m.watchSeq++
	m.watchRefreshing = false
	seq := m.watchSeq
	return tea.Batch(
		m.setToast(fmt.Sprintf("Watch mode: every %s", formatWatchDuration(d)), false),
		m.scheduleWatchTick(seq, d),
	)
}

func (m *Model) cycleWatchMode() tea.Cmd {
	if m.watchInterval <= 0 {
		return m.setWatchInterval(watchIntervals[0])
	}
	for i, d := range watchIntervals {
		if m.watchInterval == d {
			if i+1 < len(watchIntervals) {
				return m.setWatchInterval(watchIntervals[i+1])
			}
			return m.setWatchInterval(0)
		}
	}
	return m.setWatchInterval(0)
}

func formatWatchDuration(d time.Duration) string {
	secs := int(d / time.Second)
	if secs%60 == 0 && secs >= 60 {
		return fmt.Sprintf("%dm", secs/60)
	}
	return fmt.Sprintf("%ds", secs)
}

func (m *Model) fetchActiveWatch() tea.Cmd {
	m.cancelActiveFetch()
	prov := m.activeProvider()
	path := m.activePath()
	key := m.cacheKey(prov.ID(), path)
	scope := m.scope
	m.watchRefreshing = true
	seq := m.fetchSeq
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	m.fetchCancel = cancel
	return func() tea.Msg {
		defer cancel()
		items, err := prov.List(ctx, scope, path)
		return itemsLoadedMsg{seq: seq, key: key, items: items, err: err, silent: true}
	}
}

func isActiveStatus(s string) bool {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "WORKING", "QUEUED", "RUNNING", "PENDING", "PROVISIONING", "STAGING", "STOPPING", "RECONCILING", "CREATING", "DELETING", "STARTING":
		return true
	}
	return false
}

func isTerminalStatus(s string) bool {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "SUCCESS", "SUCCEEDED", "FAILURE", "FAILED", "CANCELLED", "CANCELED", "TIMEOUT", "INTERNAL_ERROR", "READY", "ACTIVE", "TERMINATED", "STOPPED":
		return true
	}
	return false
}

func isFailureStatus(s string) bool {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "FAILURE", "FAILED", "TIMEOUT", "INTERNAL_ERROR", "CANCELLED", "CANCELED":
		return true
	}
	return false
}

type statusTransition struct {
	name    string
	from    string
	to      string
	isError bool
}

func detectStatusTransitions(prev, next []resource.Item, selectedID string) (statusTransition, int) {
	if len(prev) == 0 || len(next) == 0 {
		return statusTransition{}, 0
	}
	prevByID := make(map[string]string, len(prev))
	for _, it := range prev {
		if it.ID != "" {
			prevByID[it.ID] = strings.ToUpper(strings.TrimSpace(it.Status))
		}
	}
	var all []statusTransition
	var selectedHit *statusTransition
	for _, it := range next {
		oldSt, ok := prevByID[it.ID]
		if !ok || !isActiveStatus(oldSt) {
			continue
		}
		newSt := strings.ToUpper(strings.TrimSpace(it.Status))
		if oldSt == newSt || !isTerminalStatus(newSt) {
			continue
		}
		tr := statusTransition{
			name:    it.Name,
			from:    oldSt,
			to:      newSt,
			isError: isFailureStatus(newSt),
		}
		all = append(all, tr)
		if it.ID == selectedID {
			trCopy := tr
			selectedHit = &trCopy
		}
	}
	if len(all) == 0 {
		return statusTransition{}, 0
	}
	if selectedHit != nil {
		return *selectedHit, len(all)
	}
	return all[0], len(all)
}

func (m *Model) cancelActiveFetch() {
	m.fetchSeq++
	if m.fetchCancel != nil {
		m.fetchCancel()
		m.fetchCancel = nil
	}
}

func (m *Model) fetchActive(force bool) tea.Cmd {
	m.cancelActiveFetch()
	prov := m.activeProvider()
	path := m.activePath()
	key := m.cacheKey(prov.ID(), path)

	if !force {
		if ce, ok := m.cache[key]; ok {
			m.items = ce.items
			m.lastSynced = ce.fetchedAt
			m.loadErr = nil
			m.restoreViewState(key)
			if time.Since(ce.fetchedAt) < cacheTTL {
				m.loading = false
				return nil
			}
		}
	}

	m.loading = true
	m.loadErr = nil
	seq := m.fetchSeq
	scope := m.scope
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	m.fetchCancel = cancel
	return func() tea.Msg {
		defer cancel()
		items, err := prov.List(ctx, scope, path)
		return itemsLoadedMsg{seq: seq, key: key, items: items, err: err}
	}
}

func (m *Model) fetchActiveDebounced() tea.Cmd {
	m.cancelActiveFetch()
	prov := m.activeProvider()
	path := m.activePath()
	key := m.cacheKey(prov.ID(), path)

	if ce, ok := m.cache[key]; ok {
		m.items = ce.items
		m.lastSynced = ce.fetchedAt
		m.loadErr = nil
		m.restoreViewState(key)
		if time.Since(ce.fetchedAt) < cacheTTL {
			m.loading = false
			return nil
		}
	}

	m.loading = true
	m.loadErr = nil
	seq := m.fetchSeq
	return tea.Tick(tabDebounce, func(time.Time) tea.Msg {
		return debouncedFetchMsg{seq: seq}
	})
}

func (m *Model) fetchDescribe(item resource.Item) tea.Cmd {
	prov := m.activeProvider()
	scope := m.scope
	th := m.th
	m.descSeq++
	seq := m.descSeq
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
	title := m.descTitle
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		rawObj, err := prov.Describe(ctx, scope, item)
		if err != nil {
			return describeLoadedMsg{seq: seq, title: title, err: err}
		}
		raw, hi, err := FormatYAML(rawObj, th)
		return describeLoadedMsg{seq: seq, title: title, raw: raw, body: hi, err: err}
	}
}

func (m Model) effectiveLogFilter() string {
	sev := logSeverities[m.logSevIdx]
	win := logWindows[m.logWinIdx].dur
	return logs.BuildFilterWithRange(m.logBaseFilter, m.logExtraQuery, sev, win, m.logRange, time.Now())
}

func (m *Model) fetchLogs(seq int, pageToken string, appendPage bool) tea.Cmd {
	var filter string
	if appendPage {
		m.logLoadingMore = true
		// Cloud Logging requires the exact byte-for-byte filter from page 1 when using page_token.
		filter = m.logActiveFilter
	} else {
		m.logLoading = true
		filter = m.effectiveLogFilter()
		m.logActiveFilter = filter
	}
	scope := m.scope
	fetcher := m.logFetch
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		page, err := fetcher.FetchPage(ctx, scope, logs.Query{
			Filter:    filter,
			PageSize:  60,
			PageToken: pageToken,
		})
		return logsLoadedMsg{seq: seq, append: appendPage, page: page, err: err}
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

	case debouncedFetchMsg:
		if msg.seq != m.fetchSeq {
			return m, nil
		}
		return m, m.fetchActive(false)

	case watchTickMsg:
		if msg.seq != m.watchSeq || m.watchInterval <= 0 {
			return m, nil
		}
		if m.mode != modeBrowse || m.loading || m.watchRefreshing {
			return m, m.scheduleWatchTick(m.watchSeq, m.watchInterval)
		}
		return m, m.fetchActiveWatch()

	case itemsLoadedMsg:
		if msg.seq != 0 && msg.seq != m.fetchSeq {
			return m, nil
		}
		curKey := m.cacheKey(m.activeProvider().ID(), m.activePath())
		if msg.err != nil {
			if errors.Is(msg.err, context.Canceled) {
				return m, nil
			}
			if msg.key == curKey {
				m.loading = false
				m.watchRefreshing = false
				if msg.silent && len(m.items) > 0 {
					var cmds []tea.Cmd
					cmds = append(cmds, m.setToast("Watch refresh failed: "+ShortGCPError(msg.err, m.scope.Project), true))
					if m.watchInterval > 0 {
						cmds = append(cmds, m.scheduleWatchTick(m.watchSeq, m.watchInterval))
					}
					return m, tea.Batch(cmds...)
				}
				m.loadErr = msg.err
			}
			return m, nil
		}
		now := time.Now()
		m.cache[msg.key] = cacheEntry{items: msg.items, fetchedAt: now}
		var cmds []tea.Cmd
		if msg.key == curKey {
			prevItems := m.items
			prevSelID := ""
			if sel, ok := m.selectedItem(); ok {
				prevSelID = sel.ID
			}
			if len(m.items) > 0 {
				m.saveViewState()
			}
			m.loading = false
			m.watchRefreshing = false
			m.loadErr = nil
			m.items = msg.items
			m.lastSynced = now
			m.restoreViewState(curKey)

			if msg.silent {
				if tr, total := detectStatusTransitions(prevItems, msg.items, prevSelID); total > 0 {
					note := fmt.Sprintf("%s: %s → %s", tr.name, tr.from, tr.to)
					if total > 1 {
						note += fmt.Sprintf(" (+%d more)", total-1)
					}
					cmds = append(cmds,
						m.setToast(note, tr.isError),
						tea.Notify("LazyGCP — "+m.activeProvider().Name(), note),
					)
				}
				if m.watchInterval > 0 {
					cmds = append(cmds, m.scheduleWatchTick(m.watchSeq, m.watchInterval))
				}
			}
		}
		return m, tea.Batch(cmds...)

	case describeLoadedMsg:
		if msg.seq != m.descSeq || m.mode != modeDescribe {
			return m, nil
		}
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
		if msg.seq != m.logPollSeq || (m.mode != modeLogs && m.descReturnMode != modeLogs) {
			return m, nil
		}
		m.logLoading = false
		m.logLoadingMore = false
		var toastCmd tea.Cmd
		if msg.err != nil {
			if msg.append && len(m.logEntries) > 0 {
				toastCmd = m.setToast("Load older failed: "+ShortGCPError(msg.err, m.scope.Project), true)
			} else {
				m.logErr = msg.err
			}
		} else {
			m.logErr = nil
			prevLen := len(m.logEntries)
			prevKey, hadSel := m.selectedLogKey()
			prevRowDelta := m.logCursor - m.logOffset
			wasAtLatest := !hadSel || (!m.logDesc && m.logCursor >= len(m.logFiltered)-1) || (m.logDesc && m.logCursor == 0)

			if msg.append {
				m.logEntries = append(m.logEntries, msg.page.Entries...)
				m.logNextToken = msg.page.NextPageToken
				toastCmd = m.setToast(fmt.Sprintf("Loaded %d older entries (live tail paused; Space to resume)", len(msg.page.Entries)), false)
			} else {
				m.logEntries = msg.page.Entries
				m.logNextToken = msg.page.NextPageToken
			}
			m.applyLogFilter()

			if !msg.append && (prevLen == 0 || wasAtLatest) {
				m.jumpToLatestLog()
			} else if hadSel {
				m.anchorLogEntry(prevKey, prevRowDelta)
			}
		}
		if !m.logPaused && m.mode == modeLogs {
			return m, tea.Batch(toastCmd, m.scheduleLogPoll(m.logPollSeq))
		}
		return m, toastCmd

	case logsTickMsg:
		if m.mode == modeLogs && !m.logPaused && msg.seq == m.logPollSeq && !m.logLoading && !m.logLoadingMore {
			return m, m.fetchLogs(msg.seq, "", false)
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
			return m, m.setToast(ShortGCPError(msg.err, m.scope.Project), true)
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
	m.filterInput.SetWidth(min(44, max(20, m.width-34)))
	m.paletteIn.SetWidth(min(50, max(20, m.width-34)))
	m.confirmIn.SetWidth(min(50, max(20, m.width-16)))
	m.projInput.SetWidth(min(54, max(24, m.width-16)))
	m.descSearchIn.SetWidth(min(44, max(20, m.width-24)))
	m.logQueryIn.SetWidth(min(64, max(20, m.width-32)))
	m.logFilterIn.SetWidth(min(44, max(20, m.width-34)))
	m.logRangeIn.SetWidth(min(56, max(22, m.width-36)))
	m.ensureCursorVisible()
	m.ensureDescCursorVisible()
	m.ensureLogCursorVisible()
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
		return m.switchProvider((m.activeIdx+1)%len(m.providers), true)
	case "shift+tab":
		return m.switchProvider((m.activeIdx-1+len(m.providers))%len(m.providers), true)
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		idx := int(msg.String()[0] - '1')
		if idx >= 0 && idx < len(m.providers) {
			return m.switchProvider(idx, false)
		}
		return m, nil
	case "i":
		m.showInspector = !m.showInspector
		return m, nil
	case "r":
		return m, m.fetchActive(true)
	case "w":
		return m, m.cycleWatchMode()
	case "Z":
		return m, m.applyTimezoneMode(!resource.UseUTC())
	case "/":
		m.mode = modeFilter
		cmd := m.filterInput.Focus()
		return m, cmd
	case ":":
		m.mode = modePalette
		m.paletteIn.Reset()
		m.paletteCursor = 0
		m.updatePaletteMatches()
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
			m.saveViewState()
			m.paths[m.activeProvider().ID()] = item.NextPath
			m.resetBrowseForView()
			return m, m.fetchActive(false)
		}
		m.descReturnMode = modeBrowse
		m.mode = modeDescribe
		m.resizeComponents()
		return m, m.fetchDescribe(item)
	case "d":
		item, ok := m.selectedItem()
		if !ok {
			return m, nil
		}
		m.descReturnMode = modeBrowse
		m.mode = modeDescribe
		m.resizeComponents()
		return m, m.fetchDescribe(item)
	case "l":
		return m.openLogExplorer()
	case "f", "s", "t", "T":
		if m.activeProvider().ID() == "logs" {
			lm, ok := m.initLogExplorer()
			if !ok {
				return m, nil
			}
			switch msg.String() {
			case "f":
				lm.logInputMode = logInputQuery
				return lm, tea.Batch(lm.fetchLogs(lm.logPollSeq, "", false), lm.logQueryIn.Focus())
			case "T":
				lm.logInputMode = logInputRange
				return lm, tea.Batch(lm.fetchLogs(lm.logPollSeq, "", false), lm.logRangeIn.Focus())
			case "s":
				lm.logSevIdx = (lm.logSevIdx + 1) % len(logSeverities)
				return lm, lm.fetchLogs(lm.logPollSeq, "", false)
			case "t":
				lm.logWinIdx = (lm.logWinIdx + 1) % len(logWindows)
				return lm, lm.fetchLogs(lm.logPollSeq, "", false)
			}
		}
		// Fall through to provider-specific actions (e.g. `s` SSH on Compute Engine).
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

func (m *Model) resetBrowseForView() {
	m.stopWatch()
	key := m.cacheKey(m.activeProvider().ID(), m.activePath())
	m.filterInput.SetValue(m.viewStates[key].filter)
	m.cursor = 0
	m.tableOffset = 0
	m.items = nil
	m.filtered = nil
	m.loadErr = nil
	m.lastSynced = time.Time{}
}

func (m Model) switchProvider(idx int, debounce bool) (tea.Model, tea.Cmd) {
	if idx == m.activeIdx {
		return m, nil
	}
	m.saveViewState()
	m.activeIdx = idx
	m.resetBrowseForView()
	if debounce {
		return m, m.fetchActiveDebounced()
	}
	return m, m.fetchActive(false)
}

func (m Model) switchProviderPath(id, path string) (tea.Model, tea.Cmd) {
	for i, p := range m.providers {
		if p.ID() == id {
			m.saveViewState()
			m.activeIdx = i
			m.paths[id] = path
			m.resetBrowseForView()
			return m, m.fetchActive(false)
		}
	}
	return m, m.setToast("Unknown service: "+id, true)
}

func (m Model) stepUpPath() (tea.Model, tea.Cmd) {
	m.saveViewState()
	prov := m.activeProvider()
	id := prov.ID()
	if nav, ok := prov.(resource.PathNavigator); ok {
		m.paths[id] = nav.ParentPath(m.paths[id])
	} else {
		m.paths[id] = ""
	}
	m.resetBrowseForView()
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

func (m Model) paletteCatalog() []paletteEntry {
	entries := make([]paletteEntry, 0, len(m.providers)+10)
	for _, p := range m.providers {
		entries = append(entries, paletteEntry{
			Cmd:     p.ID(),
			Desc:    p.Name(),
			Aliases: p.Aliases(),
		})
	}
	entries = append(entries,
		paletteEntry{Cmd: "backends", Desc: "Load Balancing → Backend Services", Aliases: []string{"backend", "bs"}},
		paletteEntry{Cmd: "urlmaps", Desc: "Load Balancing → URL Maps", Aliases: []string{"urlmap"}},
		paletteEntry{Cmd: "frontends", Desc: "Load Balancing → Forwarding Rules", Aliases: []string{"frontend", "fr"}},
		paletteEntry{Cmd: "certmaps", Desc: "Cert Manager → Certificate Maps", Aliases: []string{"certmap", "cm"}},
		paletteEntry{Cmd: "dnsauth", Desc: "Cert Manager → DNS Authorizations", Aliases: []string{"dns"}},
		paletteEntry{Cmd: "proj", Desc: "Switch GCP project / gcloud config", Aliases: []string{"p", "project", "projects", "ctx"}},
		paletteEntry{Cmd: "watch", Desc: "Toggle live Watch mode (15s / 30s / 60s / off)", Aliases: []string{"w", "poll"}},
		paletteEntry{Cmd: "tz", Desc: "Toggle Local / UTC timestamps", Aliases: []string{"timezone", "utc", "local"}},
		paletteEntry{Cmd: "ro", Desc: "Toggle read-only mode", Aliases: []string{"readonly", "read-only"}},
		paletteEntry{Cmd: "refresh", Desc: "Force refresh current view", Aliases: []string{"r"}},
		paletteEntry{Cmd: "quit", Desc: "Quit LazyGCP", Aliases: []string{"q", "exit"}},
	)
	return entries
}

func scorePaletteEntry(e paletteEntry, q string) int {
	if q == "" {
		return 1
	}
	cmd := strings.ToLower(e.Cmd)
	if cmd == q {
		return 0
	}
	for _, a := range e.Aliases {
		if strings.ToLower(a) == q {
			return 0
		}
	}
	if strings.HasPrefix(cmd, q) {
		return 1
	}
	for _, a := range e.Aliases {
		if strings.HasPrefix(strings.ToLower(a), q) {
			return 2
		}
	}
	desc := strings.ToLower(e.Desc)
	for _, word := range strings.Fields(desc) {
		if strings.HasPrefix(word, q) {
			return 2
		}
	}
	if strings.Contains(cmd, q) || strings.Contains(desc, q) {
		return 3
	}
	for _, a := range e.Aliases {
		if strings.Contains(strings.ToLower(a), q) {
			return 3
		}
	}
	if isSubsequence(cmd, q) || isSubsequence(desc, q) {
		return 4
	}
	return -1
}

func isSubsequence(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	ni := 0
	for hi := 0; hi < len(haystack) && ni < len(needle); hi++ {
		if haystack[hi] == needle[ni] {
			ni++
		}
	}
	return ni == len(needle)
}

func (m *Model) updatePaletteMatches() {
	q := strings.TrimPrefix(strings.TrimSpace(strings.ToLower(m.paletteIn.Value())), ":")
	catalog := m.paletteCatalog()
	buckets := [5][]paletteEntry{}
	for _, e := range catalog {
		if rank := scorePaletteEntry(e, q); rank >= 0 {
			buckets[rank] = append(buckets[rank], e)
		}
	}
	matches := make([]paletteEntry, 0, len(catalog))
	for _, b := range buckets {
		matches = append(matches, b...)
	}
	m.paletteMatches = matches
	if len(matches) == 0 {
		m.paletteCursor = 0
	} else if m.paletteCursor >= len(matches) {
		m.paletteCursor = 0
	}
}

func (m Model) handlePaletteKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.paletteIn.Blur()
		m.mode = modeBrowse
		return m, nil
	case "down", "ctrl+n", "ctrl+j":
		if len(m.paletteMatches) > 0 {
			m.paletteCursor = (m.paletteCursor + 1) % len(m.paletteMatches)
		}
		return m, nil
	case "up", "ctrl+p", "ctrl+k":
		if len(m.paletteMatches) > 0 {
			m.paletteCursor = (m.paletteCursor - 1 + len(m.paletteMatches)) % len(m.paletteMatches)
		}
		return m, nil
	case "tab":
		if len(m.paletteMatches) > 0 {
			chosen := m.paletteMatches[m.paletteCursor].Cmd
			m.paletteIn.SetValue(chosen)
			m.paletteIn.CursorEnd()
			m.updatePaletteMatches()
		}
		return m, nil
	case "enter":
		rawInput := strings.TrimPrefix(strings.TrimSpace(strings.ToLower(m.paletteIn.Value())), ":")
		cmdText := rawInput
		if !strings.Contains(rawInput, " ") && len(m.paletteMatches) > 0 && (rawInput != "" || m.paletteCursor >= 0) {
			cmdText = m.paletteMatches[m.paletteCursor].Cmd
		}
		m.paletteIn.Blur()
		m.mode = modeBrowse
		return m.runPaletteCommand(cmdText)
	}
	var cmd tea.Cmd
	m.paletteIn, cmd = m.paletteIn.Update(msg)
	m.paletteCursor = 0
	m.updatePaletteMatches()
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
	case "tz", "timezone":
		return m, m.applyTimezoneMode(!resource.UseUTC())
	case "utc":
		return m, m.applyTimezoneMode(true)
	case "local":
		return m, m.applyTimezoneMode(false)
	case "r", "refresh":
		return m, m.fetchActive(true)
	case "w", "watch", "poll":
		return m, m.cycleWatchMode()
	case "watch off", "watch 0", "watch stop":
		return m, m.setWatchInterval(0)
	case "backends", "backend", "bs":
		return m.switchProviderPath("lb", "backends")
	case "urlmaps", "urlmap":
		return m.switchProviderPath("lb", "urlmaps")
	case "frontends", "frontend", "fr":
		return m.switchProviderPath("lb", "frontends")
	case "certmaps", "certmap", "cm":
		return m.switchProviderPath("certs", "maps")
	case "dnsauth", "dns":
		return m.switchProviderPath("certs", "dnsauth")
	}
	if strings.HasPrefix(cmdText, "watch ") {
		arg := strings.TrimSpace(strings.TrimPrefix(cmdText, "watch "))
		if arg == "off" || arg == "0" || arg == "stop" {
			return m, m.setWatchInterval(0)
		}
		d, err := time.ParseDuration(arg)
		if err != nil {
			return m, m.setToast("Invalid watch interval (try e.g. 15s, 30s, 1m, off)", true)
		}
		if d < 5*time.Second {
			return m, m.setToast("Minimum watch interval is 5s", true)
		}
		return m, m.setWatchInterval(d)
	}
	for i, p := range m.providers {
		if strings.EqualFold(p.ID(), cmdText) || strings.EqualFold(p.Name(), cmdText) {
			return m.switchProvider(i, false)
		}
		for _, alias := range p.Aliases() {
			if strings.EqualFold(alias, cmdText) {
				return m.switchProvider(i, false)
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
		m.descSeq++
		m.mode = m.descReturnMode
		return m, nil
	case "q", "d":
		m.descSeq++
		m.mode = m.descReturnMode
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

func (m Model) initLogExplorer() (Model, bool) {
	if m.activeProvider().ID() == "logs" {
		m.logBaseFilter = ""
		m.logSevIdx = 1 // INFO+ for project-wide logs
		m.logTitle = "Project Logs (" + m.scope.Project + ")"
	} else {
		item, ok := m.selectedItem()
		if !ok {
			return m, false
		}
		m.logBaseFilter = item.LogFilter
		m.logSevIdx = 0 // ALL severities for a scoped resource
		m.logTitle = fmt.Sprintf("%s (%s)", item.Name, m.activeProvider().Name())
	}
	m.mode = modeLogs
	m.logPollSeq++
	m.logPaused = false
	m.logEntries = nil
	m.logFiltered = nil
	m.logCursor = 0
	m.logOffset = 0
	m.logNextToken = ""
	m.logExtraQuery = ""
	m.logActiveFilter = ""
	m.logWinIdx = 1 // 1h
	m.logRange = logs.TimeRange{}
	m.logErr = nil
	m.logInputMode = logInputNone
	m.logQueryIn.Reset()
	m.logFilterIn.Reset()
	m.logRangeIn.Reset()
	m.resizeComponents()
	return m, true
}

func (m Model) openLogExplorer() (tea.Model, tea.Cmd) {
	lm, ok := m.initLogExplorer()
	if !ok {
		return m, nil
	}
	return lm, lm.fetchLogs(lm.logPollSeq, "", false)
}

func (m *Model) resetLogQuery() {
	m.logPollSeq++
	m.logEntries = nil
	m.logFiltered = nil
	m.logCursor = 0
	m.logOffset = 0
	m.logNextToken = ""
	m.logErr = nil
}

func (m Model) logBodyHeight() int {
	// header(2) + border(2) + col header(2) + footer(1) = 7
	return max(4, m.height-7)
}

func (m *Model) applyLogFilter() {
	q := strings.TrimSpace(m.logFilterIn.Value())
	tokens := strings.Fields(strings.ToLower(q))
	m.logFiltered = m.logFiltered[:0]

	matches := func(e logs.Entry) bool {
		if len(tokens) == 0 {
			return true
		}
		hay := strings.ToLower(e.Timestamp + " " + e.Severity + " " + e.Resource + " " + e.Message)
		for _, tok := range tokens {
			if !strings.Contains(hay, tok) {
				return false
			}
		}
		return true
	}

	if m.logDesc {
		// Newest-first (API order)
		for i := range m.logEntries {
			if matches(m.logEntries[i]) {
				m.logFiltered = append(m.logFiltered, i)
			}
		}
	} else {
		// Chronological (oldest -> newest)
		for i := len(m.logEntries) - 1; i >= 0; i-- {
			if matches(m.logEntries[i]) {
				m.logFiltered = append(m.logFiltered, i)
			}
		}
	}
	if m.logCursor >= len(m.logFiltered) {
		m.logCursor = max(0, len(m.logFiltered)-1)
	}
	m.ensureLogCursorVisible()
}

func (m Model) selectedLogKey() (string, bool) {
	e, ok := m.selectedLogEntry()
	if !ok {
		return "", false
	}
	return e.InsertID + "@" + e.Timestamp, true
}

func (m *Model) jumpToLatestLog() {
	if len(m.logFiltered) == 0 {
		m.logCursor = 0
		m.logOffset = 0
		return
	}
	if m.logDesc {
		m.logCursor = 0
	} else {
		m.logCursor = len(m.logFiltered) - 1
	}
	m.ensureLogCursorVisible()
}

func (m *Model) anchorLogEntry(key string, rowDelta int) {
	for i, idx := range m.logFiltered {
		e := m.logEntries[idx]
		if e.InsertID+"@"+e.Timestamp == key {
			m.logCursor = i
			m.logOffset = max(0, i-max(0, rowDelta))
			m.ensureLogCursorVisible()
			return
		}
	}
	m.ensureLogCursorVisible()
}

func (m *Model) ensureLogCursorVisible() {
	rows := m.logBodyHeight()
	if rows <= 0 {
		return
	}
	if m.logCursor < m.logOffset {
		m.logOffset = m.logCursor
	}
	if m.logCursor >= m.logOffset+rows {
		m.logOffset = m.logCursor - rows + 1
	}
	maxOff := max(0, len(m.logFiltered)-rows)
	if m.logOffset > maxOff {
		m.logOffset = maxOff
	}
}

func (m Model) selectedLogEntry() (logs.Entry, bool) {
	if len(m.logFiltered) == 0 || m.logCursor < 0 || m.logCursor >= len(m.logFiltered) {
		return logs.Entry{}, false
	}
	return m.logEntries[m.logFiltered[m.logCursor]], true
}

func (m Model) handleLogsKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.logInputMode == logInputQuery {
		switch msg.String() {
		case "esc":
			m.logInputMode = logInputNone
			m.logQueryIn.Blur()
			return m, nil
		case "enter":
			m.logExtraQuery = strings.TrimSpace(m.logQueryIn.Value())
			m.logInputMode = logInputNone
			m.logQueryIn.Blur()
			m.resetLogQuery()
			return m, m.fetchLogs(m.logPollSeq, "", false)
		}
		var cmd tea.Cmd
		m.logQueryIn, cmd = m.logQueryIn.Update(msg)
		return m, cmd
	}

	if m.logInputMode == logInputFilter {
		switch msg.String() {
		case "esc":
			m.logFilterIn.Reset()
			m.logInputMode = logInputNone
			m.logFilterIn.Blur()
			m.applyLogFilter()
			return m, nil
		case "enter":
			m.logInputMode = logInputNone
			m.logFilterIn.Blur()
			return m, nil
		}
		var cmd tea.Cmd
		m.logFilterIn, cmd = m.logFilterIn.Update(msg)
		m.applyLogFilter()
		return m, cmd
	}

	if m.logInputMode == logInputRange {
		switch msg.String() {
		case "esc":
			m.logInputMode = logInputNone
			m.logRangeIn.Blur()
			return m, nil
		case "enter":
			raw := strings.TrimSpace(m.logRangeIn.Value())
			if raw == "" {
				m.logRange = logs.TimeRange{}
				m.logInputMode = logInputNone
				m.logRangeIn.Blur()
				m.resetLogQuery()
				return m, tea.Batch(m.setToast("Cleared custom range (using window "+logWindows[m.logWinIdx].label+")", false), m.fetchLogs(m.logPollSeq, "", false))
			}
			loc := resource.DisplayLocation()
			tr, err := logs.ParseTimeRange(raw, time.Now().In(loc))
			if err != nil {
				return m, m.setToast(err.Error(), true)
			}
			m.logRange = tr
			m.logPaused = true // historical window; user can Space to resume
			m.logInputMode = logInputNone
			m.logRangeIn.Blur()
			m.resetLogQuery()
			tz := resource.TimezoneLabel()
			return m, tea.Batch(m.setToast("Range set: "+logs.FormatTimeRange(tr, loc)+" "+tz, false), m.fetchLogs(m.logPollSeq, "", false))
		}
		var cmd tea.Cmd
		m.logRangeIn, cmd = m.logRangeIn.Update(msg)
		return m, cmd
	}

	switch msg.String() {
	case "esc":
		if m.logFilterIn.Value() != "" {
			m.logFilterIn.Reset()
			m.applyLogFilter()
			return m, nil
		}
		m.mode = modeBrowse
		m.logPollSeq++
		return m, nil
	case "q":
		m.mode = modeBrowse
		m.logPollSeq++
		return m, nil
	case "j", "down":
		if m.logCursor < len(m.logFiltered)-1 {
			m.logCursor++
			m.ensureLogCursorVisible()
		}
		return m, nil
	case "k", "up":
		if m.logCursor > 0 {
			m.logCursor--
			m.ensureLogCursorVisible()
		}
		return m, nil
	case "ctrl+d", "pgdown":
		step := max(1, m.logBodyHeight()/2)
		m.logCursor = min(max(0, len(m.logFiltered)-1), m.logCursor+step)
		m.ensureLogCursorVisible()
		return m, nil
	case "ctrl+u", "pgup":
		step := max(1, m.logBodyHeight()/2)
		m.logCursor = max(0, m.logCursor-step)
		m.ensureLogCursorVisible()
		return m, nil
	case "g", "home":
		m.logCursor = 0
		m.ensureLogCursorVisible()
		return m, nil
	case "G", "end":
		if len(m.logFiltered) > 0 {
			m.logCursor = len(m.logFiltered) - 1
			m.ensureLogCursorVisible()
		}
		return m, nil
	case "enter", "d":
		entry, ok := m.selectedLogEntry()
		if !ok {
			return m, nil
		}
		rawObj := entry.Raw
		if rawObj == nil {
			rawObj = entry
		}
		raw, hi, err := FormatYAML(rawObj, m.th)
		m.descSeq++
		m.descTitle = fmt.Sprintf("Log Entry / %s (%s)", entry.Resource, logs.ShortTimestamp(entry.Timestamp))
		m.descReturnMode = modeLogs
		m.descLoading = false
		m.descErr = err
		m.descRawYAML = raw
		m.descRawLines = strings.Split(raw, "\n")
		m.descHiLines = strings.Split(hi, "\n")
		m.descCursor = 0
		m.descOffset = 0
		m.descSearchIn.Reset()
		m.descSearching = false
		m.descMatches = nil
		m.mode = modeDescribe
		return m, nil
	case "s":
		m.logSevIdx = (m.logSevIdx + 1) % len(logSeverities)
		m.resetLogQuery()
		return m, m.fetchLogs(m.logPollSeq, "", false)
	case "t":
		m.logRange = logs.TimeRange{}
		m.logWinIdx = (m.logWinIdx + 1) % len(logWindows)
		m.resetLogQuery()
		return m, m.fetchLogs(m.logPollSeq, "", false)
	case "T":
		m.logInputMode = logInputRange
		m.logRangeIn.Prompt = fmt.Sprintf("range (%s): ", resource.TimezoneLabel())
		if !m.logRange.IsZero() {
			m.logRangeIn.SetValue(logs.FormatTimeRange(m.logRange, resource.DisplayLocation()))
			m.logRangeIn.CursorEnd()
		}
		return m, m.logRangeIn.Focus()
	case "Z":
		return m, m.applyTimezoneMode(!resource.UseUTC())
	case "o":
		prevKey, hadSel := m.selectedLogKey()
		m.logDesc = !m.logDesc
		m.applyLogFilter()
		if hadSel {
			m.anchorLogEntry(prevKey, m.logBodyHeight()/2)
		} else {
			m.jumpToLatestLog()
		}
		label := "Chronological (oldest → newest)"
		if m.logDesc {
			label = "Newest first"
		}
		return m, m.setToast("Order: "+label, false)
	case "f":
		m.logInputMode = logInputQuery
		m.logQueryIn.SetValue(m.logExtraQuery)
		m.logQueryIn.CursorEnd()
		return m, m.logQueryIn.Focus()
	case "/":
		m.logInputMode = logInputFilter
		return m, m.logFilterIn.Focus()
	case "m":
		if m.logNextToken == "" {
			return m, m.setToast("No older log entries available", false)
		}
		if m.logLoadingMore || m.logLoading {
			return m, nil
		}
		m.logPaused = true
		return m, m.fetchLogs(m.logPollSeq, m.logNextToken, true)
	case "space", " ":
		m.logPaused = !m.logPaused
		m.logPollSeq++
		if !m.logPaused {
			m.logNextToken = ""
			return m, tea.Batch(m.setToast("Live tail resumed", false), m.fetchLogs(m.logPollSeq, "", false))
		}
		m.logLoading = false
		return m, m.setToast("Live tail paused", false)
	case "r":
		m.logPollSeq++
		m.logNextToken = ""
		return m, m.fetchLogs(m.logPollSeq, "", false)
	case "y":
		f := m.logActiveFilter
		if f == "" {
			f = m.effectiveLogFilter()
		}
		cmd := []string{"gcloud", "logging", "read", f, "--project=" + m.scope.Project, "--limit=60"}
		cmdStr := resource.FormatCommand(cmd)
		return m, tea.Batch(tea.SetClipboard(cmdStr), m.setToast("Copied gcloud logging read command", false))
	}
	return m, nil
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
		m.saveViewState()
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
		m.resetBrowseForView()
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

func (m Model) palettePopupHeight() int {
	if m.mode != modePalette {
		return 0
	}
	rows := len(m.paletteMatches)
	if rows == 0 {
		rows = 1
	}
	if rows > 6 {
		rows = 6
	}
	return rows + 2 // top & bottom border
}

func (m Model) layoutMetrics() (bodyH, detailsH, tableH int, showRail bool) {
	showRail = m.width >= 96
	palH := m.palettePopupHeight()
	if showRail {
		bodyH = max(12, m.height-1-palH) // 1-line footer + optional palette popup
	} else {
		bodyH = max(10, m.height-2-palH) // 1-line compact header + 1-line footer + optional palette popup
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
	palPopup := ""
	if m.mode == modePalette {
		palPopup = m.renderPalettePopup(m.width, m.palettePopupHeight())
	}

	if !showRail {
		compactHdr := m.renderCompactHeader()
		rightCol := m.renderMainColumn(m.width, tableH, detailsH)
		if palPopup != "" {
			return lipgloss.JoinVertical(lipgloss.Left, compactHdr, rightCol, palPopup, footer)
		}
		return lipgloss.JoinVertical(lipgloss.Left, compactHdr, rightCol, footer)
	}

	railW := min(30, max(26, m.width/5))
	mainW := max(40, m.width-railW-1)
	leftRail := m.renderLeftRail(railW, bodyH)
	rightCol := m.renderMainColumn(mainW, tableH, detailsH)
	workspace := lipgloss.JoinHorizontal(lipgloss.Top, leftRail, " ", rightCol)
	if palPopup != "" {
		return lipgloss.JoinVertical(lipgloss.Left, workspace, palPopup, footer)
	}
	return lipgloss.JoinVertical(lipgloss.Left, workspace, footer)
}

func (m Model) renderPalettePopup(width, boxH int) string {
	innerW := max(20, width-4)
	maxRows := max(1, boxH-2)

	var lines []string
	if len(m.paletteMatches) == 0 {
		lines = append(lines, m.th.metaText.Render("  No matching commands"))
	} else {
		start := 0
		if m.paletteCursor >= maxRows {
			start = m.paletteCursor - maxRows + 1
		}
		end := min(len(m.paletteMatches), start+maxRows)
		cmdW := 13
		for i := start; i < end; i++ {
			e := m.paletteMatches[i]
			selected := i == m.paletteCursor

			cmdText := PadCell(":"+e.Cmd, cmdW)
			aliasStr := ""
			if len(e.Aliases) > 0 && innerW >= 54 {
				aliasStr = strings.Join(e.Aliases, ", ")
			}

			descBudget := max(10, innerW-2-cmdW-1)
			if aliasStr != "" {
				aliasBudget := min(26, innerW/3)
				aliasStr = TruncateCell(aliasStr, aliasBudget)
				descBudget = max(10, innerW-2-cmdW-1-len(aliasStr)-2)
			}
			descText := PadCell(e.Desc, descBudget)

			if selected {
				row := "▌ " + cmdText + " " + descText
				if aliasStr != "" {
					gap := max(1, innerW-lipgloss.Width(row)-len(aliasStr))
					row += strings.Repeat(" ", gap) + aliasStr
				}
				row = PadCell(row, innerW)
				lines = append(lines, m.th.rowSelected.Render(row))
			} else {
				prefix := "  " + m.th.keyHint.Render(cmdText) + " " + m.th.fieldVal.Render(descText)
				if aliasStr != "" {
					gap := max(1, innerW-2-cmdW-1-descBudget-len(aliasStr))
					prefix += strings.Repeat(" ", gap) + m.th.metaText.Render(aliasStr)
				}
				lines = append(lines, prefix)
			}
		}
	}

	return m.th.paneFocused.Width(width).Height(boxH).Padding(0, 1).Render(strings.Join(lines, "\n"))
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

func (m *Model) applyTimezoneMode(utc bool) tea.Cmd {
	resource.SetUseUTC(utc)
	tz := resource.TimezoneLabel()
	m.logRangeIn.Prompt = fmt.Sprintf("range (%s): ", tz)
	// Clear cached formatted rows so all services re-render timestamps in the new timezone.
	m.cache = make(map[string]cacheEntry)
	label := tz + " (local)"
	if utc {
		label = "UTC"
	}
	toast := m.setToast("Timezone: "+label, false)
	if m.mode == modeLogs {
		// Log Explorer entries carry raw RFC3339 timestamps and re-format on render immediately.
		return toast
	}
	return tea.Batch(toast, m.fetchActive(true))
}

func (m Model) contextPills() []string {
	var pills []string
	if auth.IsProdProject(m.scope.Project) {
		pills = append(pills, m.th.prodBadge.Render("PROD"))
	}
	if m.scope.ReadOnly {
		pills = append(pills, m.th.roBadge.Render("RO"))
	}
	if resource.UseUTC() {
		pills = append(pills, m.th.envBadge.Render("UTC"))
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

	isLogsTab := m.activeProvider().ID() == "logs"
	item, ok := m.selectedItem()
	if !ok {
		if isLogsTab {
			addAction("l", "Log Explorer", false)
			addAction("f", "Query filter", false)
			addAction("T", "Time range", false)
			addAction("s", "Severity filter", false)
		} else {
			lines = append(lines, m.th.metaText.Render("No selection"))
		}
		return m.th.pane.Width(boxW).Height(boxH).Padding(0, 1).Render(strings.Join(lines, "\n"))
	}

	if isLogsTab {
		addAction("l", "Log Explorer", false)
		addAction("f", "Query filter", false)
		addAction("T", "Time range", false)
		addAction("s", "Severity filter", false)
		addAction("d", "Describe YAML", false)
		addAction("y", "Copy gcloud cmd", false)
		return m.th.pane.Width(boxW).Height(boxH).Padding(0, 1).Render(strings.Join(lines, "\n"))
	}

	if item.IsContainer {
		addAction("↵", "Open "+item.Name, false)
	}
	addAction("d", "Describe YAML", false)
	if item.LogFilter != "" {
		addAction("l", "Log Explorer", false)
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
	if m.watchInterval > 0 {
		icon := "●"
		if m.watchRefreshing {
			icon = "⟳"
		}
		titleLeft += "  " + m.th.statusStyle(resource.ToneOK).Render(fmt.Sprintf("%s WATCH %s", icon, formatWatchDuration(m.watchInterval)))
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
		return titleLine + "\n" + header + "\n" + sep + "\n" + RenderErrorBlock(m.loadErr, m.scope.Project, width, bodyRows, m.th)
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
		count := ""
		if len(m.paletteMatches) > 0 {
			count = m.th.metaText.Render(fmt.Sprintf("%d/%d  ", m.paletteCursor+1, len(m.paletteMatches)))
		}
		hints := fmt.Sprintf("%s%s complete  %s select  %s run  %s cancel",
			count,
			m.th.keyHint.Render("Tab"),
			m.th.keyHint.Render("↑↓"),
			m.th.keyHint.Render("Enter"),
			m.th.keyHint.Render("Esc"),
		)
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

	hints := fmt.Sprintf("%s palette  %s filter  %s project  %s watch  %s details  %s refresh  %s help  %s quit",
		m.th.keyHint.Render(":"), m.th.keyHint.Render("/"), m.th.keyHint.Render("p"),
		m.th.keyHint.Render("w"), m.th.keyHint.Render("i"), m.th.keyHint.Render("r"),
		m.th.keyHint.Render("?"), m.th.keyHint.Render("q"))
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
		content = RenderErrorBlock(m.descErr, m.scope.Project, innerW, rows, m.th)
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
	switch {
	case m.logLoadingMore:
		state = m.spin.View() + " " + m.th.metaText.Render("loading older")
	case m.logLoading:
		state = m.spin.View() + " " + m.th.metaText.Render("querying")
	case m.logPaused:
		state = m.th.statusStyle(resource.ToneWarn).Render("❚❚ PAUSED")
	}

	sevChip := m.th.envBadge.Render("SEV:" + logSeverities[m.logSevIdx])
	winChip := m.th.envBadge.Render("WIN:" + logWindows[m.logWinIdx].label)
	if !m.logRange.IsZero() {
		winChip = m.th.envBadge.Render("RANGE:" + logs.FormatTimeRange(m.logRange, resource.DisplayLocation()) + " " + resource.TimezoneLabel())
	}
	ordChip := m.th.envBadge.Render("ORD:↑")
	if m.logDesc {
		ordChip = m.th.envBadge.Render("ORD:↓")
	}
	tzChip := m.th.envBadge.Render("TZ:" + resource.TimezoneLabel())
	countChip := m.th.metaText.Render(fmt.Sprintf("(%d)", len(m.logFiltered)))
	if len(m.logFiltered) > 0 {
		countChip = m.th.metaText.Render(fmt.Sprintf("(%d/%d)", m.logCursor+1, len(m.logFiltered)))
	}
	moreChip := ""
	if m.logNextToken != "" {
		moreChip = "  " + m.th.keyHint.Render("[m] older")
	}

	hdr := m.th.brandBadge.Render("LOGS") + "  " + m.th.projectName.Render(m.logTitle) + "  " + state + "  " + sevChip + " " + winChip + " " + ordChip + " " + tzChip + " " + countChip + moreChip
	eff := m.logActiveFilter
	if eff == "" {
		eff = m.effectiveLogFilter()
	}
	if eff == "" {
		eff = "(all project logs)"
	}
	sub := m.th.metaText.Render("query: " + TruncateCell(eff, max(20, m.width-12)))
	top := lipgloss.NewStyle().Padding(0, 1).Render(TruncateCell(hdr, max(20, m.width-2)) + "\n" + sub)

	innerW := max(24, m.width-4)
	rows := m.logBodyHeight()
	tsW, sevW := 19, 7
	resW := min(24, max(14, innerW/5))
	msgW := max(14, innerW-tsW-sevW-resW-7)

	hdrRow := "  " +
		m.th.tableHeader.Render(PadCell("TIMESTAMP", tsW)) + " " +
		m.th.tableHeader.Render(PadCell("SEV", sevW)) + " " +
		m.th.tableHeader.Render(PadCell("RESOURCE", resW)) + " " +
		m.th.tableHeader.Render(PadCell("MESSAGE", msgW))
	sepRow := lipgloss.NewStyle().Foreground(m.th.border).Render(strings.Repeat("─", innerW))

	var body string
	switch {
	case m.logErr != nil:
		body = RenderErrorBlock(m.logErr, m.scope.Project, innerW, rows, m.th)
	case m.logLoading && len(m.logEntries) == 0:
		body = m.spin.View() + " " + m.th.metaText.Render("Querying Cloud Logging...")
	case len(m.logFiltered) == 0:
		body = m.th.metaText.Render("No matching entries. Try `s` (severity), `t` (time window), or `f` (query).")
	default:
		end := min(len(m.logFiltered), m.logOffset+rows)
		lines := make([]string, 0, end-m.logOffset)
		for i := m.logOffset; i < end; i++ {
			e := m.logEntries[m.logFiltered[i]]
			ts := PadCell(logs.ShortTimestamp(e.Timestamp), tsW)
			sev := PadCell(e.Severity, sevW)
			res := PadCell(e.Resource, resW)
			msg := PadCell(logs.OneLine(e.Message), msgW)
			if i == m.logCursor {
				row := m.th.rowSelected.Render(ts + " " + sev + " " + res + " " + msg)
				lines = append(lines, m.th.actionKey.Render("▌ ")+row)
			} else {
				line := "  " +
					m.th.metaText.Render(ts) + " " +
					m.th.statusStyle(logs.SeverityTone(e.Severity)).Bold(true).Render(sev) + " " +
					m.th.fieldKey.Render(res) + " " +
					m.th.fieldVal.Render(msg)
				lines = append(lines, line)
			}
		}
		body = strings.Join(lines, "\n")
	}

	box := m.th.paneFocused.Width(max(24, m.width)).Height(max(6, m.height-3)).Padding(0, 1).Render(hdrRow + "\n" + sepRow + "\n" + body)

	var bot string
	switch m.logInputMode {
	case logInputQuery:
		right := fmt.Sprintf("%s run query  %s cancel", m.th.keyHint.Render("Enter"), m.th.keyHint.Render("Esc"))
		bot = m.renderFooterRow(m.logQueryIn.View(), right)
	case logInputFilter:
		right := fmt.Sprintf("%s apply  %s clear", m.th.keyHint.Render("Enter"), m.th.keyHint.Render("Esc"))
		bot = m.renderFooterRow(m.logFilterIn.View(), right)
	case logInputRange:
		right := fmt.Sprintf("%s apply (blank clears)  %s cancel", m.th.keyHint.Render("Enter"), m.th.keyHint.Render("Esc"))
		if m.toastErr && m.toastText != "" {
			right = m.th.toastErr.Render("✖ " + m.toastText)
		}
		bot = m.renderFooterRow(m.logRangeIn.View(), right)
	default:
		var left string
		if m.toastText != "" {
			if m.toastErr {
				left = m.th.toastErr.Render("✖ " + m.toastText)
			} else {
				left = m.th.toastOK.Render("✓ " + m.toastText)
			}
		} else {
			left = m.th.metaText.Render("Enter YAML")
		}
		if q := m.logFilterIn.Value(); q != "" {
			left += "   " + m.th.envBadge.Render("/ "+q) + " " + m.th.metaText.Render("(Esc clear)")
		}
		right := fmt.Sprintf("%s sev  %s win  %s range  %s ord  %s tz  %s query  %s filter  %s older  %s pause  %s copy  %s back",
			m.th.keyHint.Render("s"), m.th.keyHint.Render("t"), m.th.keyHint.Render("T"),
			m.th.keyHint.Render("o"), m.th.keyHint.Render("Z"), m.th.keyHint.Render("f"), m.th.keyHint.Render("/"),
			m.th.keyHint.Render("m"), m.th.keyHint.Render("Space"), m.th.keyHint.Render("y"), m.th.keyHint.Render("Esc"))
		bot = m.renderFooterRow(left, right)
	}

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
		{"Tab / Shift+Tab / 1-9", "Switch GCP service"},
		{"Enter / Backspace", "Drill into container (GCS, Run Jobs, LB, Cert Manager) or describe"},
		{"/", "Filter current table"},
		{":", "Palette (:gce, :run, :jobs, :build, :gcs, :gke, :logs, :lb, :certs, :backends, :certmaps)"},
		{"p", "Switch GCP project / gcloud config"},
		{"d", "Full-screen YAML describe (/ search, n/N next, y value, Y all)"},
		{"l", "Live scoped Cloud Logging tail"},
		{"y", "Copy equivalent gcloud command"},
		{"w", "Watch mode: auto-refresh current view (15s / 30s / 60s / off) + status alerts"},
		{"Z", "Toggle timestamps between Local timezone and UTC (:tz)"},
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
