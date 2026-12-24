package ui

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
	"github.com/dikesh/lazygcp/internal/services/demo"
)

func TestFilterItemsMultiToken(t *testing.T) {
	items := []resource.Item{
		{Name: "api-gateway-01", Location: "us-central1-a", Status: "RUNNING", Columns: []string{"api-gateway-01", "us-central1-a", "e2-standard-4"}},
		{Name: "api-worker-01", Location: "us-central1-b", Status: "TERMINATED", Columns: []string{"api-worker-01", "us-central1-b", "n2-standard-8"}},
	}

	got := FilterItems(items, "api running")
	if len(got) != 1 || got[0].Name != "api-gateway-01" {
		t.Fatalf("expected only api-gateway-01, got %+v", got)
	}
	if len(FilterItems(items, "  ")) != 2 {
		t.Fatalf("expected blank filter to return all items")
	}
}

func TestComputeColumnWidthsFitsBudget(t *testing.T) {
	cols := []resource.Column{
		{Title: "NAME", MinWidth: 16, Weight: 3},
		{Title: "ZONE", MinWidth: 14, Weight: 2},
		{Title: "STATUS", MinWidth: 10, Weight: 1},
	}
	widths := ComputeColumnWidths(cols, 80)
	sum := 0
	for _, w := range widths {
		if w < 10 {
			t.Fatalf("column width %d below min", w)
		}
		sum += w
	}
	gaps := (len(cols) - 1) * 2
	if sum+gaps != 80 {
		t.Fatalf("expected total width 80, got %d", sum+gaps)
	}
}

func TestModelDemoFlowsAndGuardrails(t *testing.T) {
	providers, logFetcher := demo.NewProviders()
	m := NewModel(Config{
		Scope: auth.Scope{
			Project:    "prod-payments-eu",
			Account:    "dikesh@corp.dev",
			Region:     "us-central1",
			ConfigName: "prod",
			Demo:       true,
		},
		Providers:    providers,
		LogFetcher:   logFetcher,
		DemoProjects: demo.Projects(),
	})

	// Simulate window size + initial load.
	var next tea.Model = m
	next, _ = next.Update(tea.WindowSizeMsg{Width: 120, Height: 34})
	m = next.(Model)
	items, err := m.activeProvider().List(t.Context(), m.scope, "")
	if err != nil {
		t.Fatal(err)
	}
	next, _ = m.Update(itemsLoadedMsg{key: m.cacheKey("gce", ""), items: items})
	m = next.(Model)

	if len(m.filtered) != 5 {
		t.Fatalf("expected 5 demo GCE instances, got %d", len(m.filtered))
	}
	if !strings.Contains(m.View().Content, "PROD") {
		t.Fatalf("expected PROD badge in rendered header")
	}

	// Destructive action `x` (Stop) opens confirmation modal and rejects wrong name.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	m = next.(Model)
	if m.mode != modeConfirm {
		t.Fatalf("expected modeConfirm after pressing x, got %v", m.mode)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.mode != modeConfirm || !m.toastErr {
		t.Fatalf("expected empty confirmation to stay in modal with error toast")
	}
	// Escape cancels modal.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.mode != modeBrowse {
		t.Fatalf("expected Esc to return to modeBrowse, got %v", m.mode)
	}

	// Read-only mode via `:ro` blocks destructive action outright.
	next, _ = m.runPaletteCommand("ro")
	m = next.(Model)
	if !m.scope.ReadOnly {
		t.Fatalf("expected :ro to enable read-only mode")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	m = next.(Model)
	if m.mode != modeBrowse || !m.toastErr {
		t.Fatalf("expected read-only mode to block destructive action")
	}

	// Switch to GCS via command palette and drill into bucket.
	next, _ = m.runPaletteCommand("gcs")
	m = next.(Model)
	if m.activeProvider().ID() != "gcs" {
		t.Fatalf("expected gcs provider, got %s", m.activeProvider().ID())
	}
	buckets, _ := m.activeProvider().List(t.Context(), m.scope, "")
	next, _ = m.Update(itemsLoadedMsg{key: m.cacheKey("gcs", ""), items: buckets})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.activePath() == "" {
		t.Fatalf("expected Enter on GCS bucket to drill down")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	m = next.(Model)
	if m.activePath() != "" {
		t.Fatalf("expected Backspace to return to bucket root, got %q", m.activePath())
	}
}

func TestExtractYAMLValue(t *testing.T) {
	lines := []string{
		"name: checkout-api",
		`uri: "https://checkout-api.run.app"`,
		"tags:",
		"  - http",
		"  - 'iap-ssh'",
		"template:",
		"  containers:",
		"    - name: app",
		"      env:",
		"        - name: DB_HOST",
		"          value: 10.128.4.10",
	}

	if lbl, val := ExtractYAMLValue(lines, 0); lbl != "name" || val != "checkout-api" {
		t.Fatalf("line 0: got (%q, %q)", lbl, val)
	}
	if lbl, val := ExtractYAMLValue(lines, 1); lbl != "uri" || val != "https://checkout-api.run.app" {
		t.Fatalf("line 1: got (%q, %q)", lbl, val)
	}
	if lbl, val := ExtractYAMLValue(lines, 3); lbl != "item" || val != "http" {
		t.Fatalf("line 3: got (%q, %q)", lbl, val)
	}
	if lbl, val := ExtractYAMLValue(lines, 4); lbl != "item" || val != "iap-ssh" {
		t.Fatalf("line 4: got (%q, %q)", lbl, val)
	}
	if lbl, val := ExtractYAMLValue(lines, 2); lbl != "tags" || val != "- http\n- 'iap-ssh'" {
		t.Fatalf("line 2 block: got (%q, %q)", lbl, val)
	}
	if lbl, val := ExtractYAMLValue(lines, 10); lbl != "value" || val != "10.128.4.10" {
		t.Fatalf("line 10: got (%q, %q)", lbl, val)
	}
}

func TestDescribeSearchAndYank(t *testing.T) {
	providers, logFetcher := demo.NewProviders()
	m := NewModel(Config{
		Scope: auth.Scope{
			Project: "prod-payments-eu",
			Demo:    true,
		},
		Providers:    providers,
		LogFetcher:   logFetcher,
		DemoProjects: demo.Projects(),
	})

	var next tea.Model = m
	next, _ = next.Update(tea.WindowSizeMsg{Width: 120, Height: 34})
	m = next.(Model)

	// Switch to Cloud Run (tab 2) and load demo services.
	next, _ = m.runPaletteCommand("run")
	m = next.(Model)
	runItems, err := m.activeProvider().List(t.Context(), m.scope, "")
	if err != nil {
		t.Fatal(err)
	}
	next, _ = m.Update(itemsLoadedMsg{key: m.cacheKey("run", ""), items: runItems})
	m = next.(Model)

	// Open Describe YAML, load it, search for DB_HOST value, and yank just the value.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	m = next.(Model)
	raw, hi, err := FormatYAML(runItems[0].Raw, m.th)
	if err != nil {
		t.Fatal(err)
	}
	next, _ = m.Update(describeLoadedMsg{seq: m.descSeq, title: "Cloud Run / checkout-api", raw: raw, body: hi})
	m = next.(Model)

	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	m.descSearchIn.SetValue("10.128.4.10")
	m.updateDescMatches()
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if len(m.descMatches) != 1 {
		t.Fatalf("expected 1 search match for DB_HOST IP, got %d", len(m.descMatches))
	}
	if !strings.Contains(m.descRawLines[m.descCursor], "10.128.4.10") {
		t.Fatalf("expected cursor on DB_HOST value line, got %q", m.descRawLines[m.descCursor])
	}

	next, _ = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	if m.toastText != "Copied value" {
		t.Fatalf("expected toast 'Copied value', got %q", m.toastText)
	}
}

func TestLogExplorerControlsAndInspectReturn(t *testing.T) {
	providers, logFetcher := demo.NewProviders()
	m := NewModel(Config{
		Scope:        auth.Scope{Project: "prod-payments-eu", Demo: true},
		Providers:    providers,
		LogFetcher:   logFetcher,
		DemoProjects: demo.Projects(),
	})

	var next tea.Model = m
	next, _ = next.Update(tea.WindowSizeMsg{Width: 140, Height: 34})
	m = next.(Model)

	// Switch to :logs and press `l` to open Project Log Explorer (works even with no rows loaded yet).
	next, _ = m.runPaletteCommand("logs")
	m = next.(Model)
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'l', Text: "l"})
	m = next.(Model)
	if m.mode != modeLogs {
		t.Fatalf("expected modeLogs, got %v", m.mode)
	}
	next, _ = m.Update(cmd())
	m = next.(Model)
	if len(m.logEntries) != 5 || m.logNextToken != "page-2" {
		t.Fatalf("expected 5 page-1 entries + page-2 token, got %d / %q", len(m.logEntries), m.logNextToken)
	}
	// Default order is chronological (oldest -> newest) with cursor landing on the latest entry at bottom.
	if m.logDesc || m.logCursor != 4 {
		t.Fatalf("expected chronological default with cursor at latest (4), got desc=%v cursor=%d", m.logDesc, m.logCursor)
	}
	latestEntry, _ := m.selectedLogEntry()

	// Press `m` to load older page -> must reuse exact page-1 filter, prepend older rows above, and keep cursor anchored on latestEntry.
	page1Filter := m.logActiveFilter
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m = next.(Model)
	next, _ = m.Update(cmd())
	m = next.(Model)
	if !m.logPaused || len(m.logEntries) != 7 || m.logNextToken != "" {
		t.Fatalf("expected paused=true, 7 entries, empty token; got paused=%v n=%d tok=%q", m.logPaused, len(m.logEntries), m.logNextToken)
	}
	if m.logEntries[5].Raw.(map[string]any)["filter"] != page1Filter {
		t.Fatalf("expected page 2 to reuse exact page-1 filter %q, got %q", page1Filter, m.logEntries[5].Raw.(map[string]any)["filter"])
	}
	anchored, _ := m.selectedLogEntry()
	if anchored.InsertID != latestEntry.InsertID || m.logCursor != 6 {
		t.Fatalf("expected cursor anchored on latestEntry at idx 6, got %q at %d", anchored.InsertID, m.logCursor)
	}

	// Press Space (tea.KeySpace -> "space" in Bubble Tea v2) to resume then pause live streaming.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	if m.logPaused {
		t.Fatalf("expected Space to resume live tail")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	if !m.logPaused {
		t.Fatalf("expected Space to pause live tail")
	}

	// Press `o` to flip to newest-first -> keeps same entry highlighted (now at idx 0), then `o` back to chronological.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	m = next.(Model)
	if !m.logDesc || m.logCursor != 0 {
		t.Fatalf("expected newest-first with same entry anchored at 0, got desc=%v cursor=%d", m.logDesc, m.logCursor)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	m = next.(Model)
	if m.logDesc || m.logCursor != 6 {
		t.Fatalf("expected flip back to chronological with cursor at 6, got desc=%v cursor=%d", m.logDesc, m.logCursor)
	}

	// Press `Enter` to inspect highlighted log entry in Describe YAML, then `Esc` returns to modeLogs.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.mode != modeDescribe || m.descReturnMode != modeLogs {
		t.Fatalf("expected modeDescribe returning to modeLogs, got mode=%v ret=%v", m.mode, m.descReturnMode)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	if m.mode != modeLogs {
		t.Fatalf("expected Esc from log entry Describe to return to modeLogs, got %v", m.mode)
	}

	// Press `s` twice (INFO -> WARNING -> ERROR) and verify server-side severity filter reduces entries.
	next, _ = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	m = next.(Model)
	next, cmd = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	m = next.(Model)
	next, _ = m.Update(cmd())
	m = next.(Model)
	if logSeverities[m.logSevIdx] != "ERROR" {
		t.Fatalf("expected severity ERROR, got %s", logSeverities[m.logSevIdx])
	}
	if len(m.logEntries) != 1 || m.logEntries[0].Severity != "ERROR" {
		t.Fatalf("expected only ERROR entry after severity cycle, got %+v", m.logEntries)
	}

	// Press `T` to enter custom local timestamp range "15:35 .. 15:45".
	next, _ = m.Update(tea.KeyPressMsg{Code: 'T', Text: "T"})
	m = next.(Model)
	if m.logInputMode != logInputRange {
		t.Fatalf("expected logInputRange mode, got %d", m.logInputMode)
	}
	m.logRangeIn.SetValue("15:35 .. 15:45")
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.logRange.IsZero() || !m.logPaused {
		t.Fatalf("expected non-zero logRange and paused live tail, got range=%+v paused=%v", m.logRange, m.logPaused)
	}
	eff := m.effectiveLogFilter()
	wantFrom := `timestamp>="` + m.logRange.From.UTC().Format(time.RFC3339) + `"`
	wantTo := `timestamp<="` + m.logRange.To.UTC().Format(time.RFC3339) + `"`
	if !strings.Contains(eff, wantFrom) || !strings.Contains(eff, wantTo) {
		t.Fatalf("expected range bounds %q and %q in filter, got %q", wantFrom, wantTo, eff)
	}
}

func TestStaleDescribeAndProjectSwitchClearing(t *testing.T) {
	providers, logFetcher := demo.NewProviders()
	m := NewModel(Config{
		Scope:        auth.Scope{Project: "prod-payments-eu", Demo: true},
		Providers:    providers,
		LogFetcher:   logFetcher,
		DemoProjects: demo.Projects(),
	})

	var next tea.Model = m
	next, _ = next.Update(tea.WindowSizeMsg{Width: 140, Height: 34})
	m = next.(Model)
	items, _ := providers[0].List(t.Context(), m.scope, "")
	next, _ = m.Update(itemsLoadedMsg{key: m.cacheKey("gce", ""), items: items})
	m = next.(Model)

	// Open Describe on item 0 -> capture stale response -> Esc -> open Describe on item 1 -> stale msg must be ignored.
	next, cmdA := m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	m = next.(Model)
	staleMsg := cmdA()

	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	next, cmdB := m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	m = next.(Model)
	next, _ = m.Update(cmdB())
	m = next.(Model)
	wantYAML := m.descRawYAML

	next, _ = m.Update(staleMsg)
	m = next.(Model)
	if m.descRawYAML != wantYAML {
		t.Fatalf("stale describeLoadedMsg overwrote current Describe YAML")
	}

	// Switching project clears stale rows and lastSynced immediately while new project fetches.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	m = next.(Model)
	next, _ = m.Update(projectsLoadedMsg{projects: demo.Projects()})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if len(m.items) != 0 || len(m.filtered) != 0 || !m.lastSynced.IsZero() {
		t.Fatalf("expected project switch to clear stale items/lastSynced immediately, got items=%d synced=%v", len(m.items), m.lastSynced)
	}
}

func TestViewStateRestoresCursorOnStepUpAndTabSwitch(t *testing.T) {
	providers, logFetcher := demo.NewProviders()
	m := NewModel(Config{
		Scope:        auth.Scope{Project: "prod-payments-eu", Demo: true},
		Providers:    providers,
		LogFetcher:   logFetcher,
		DemoProjects: demo.Projects(),
	})

	var next tea.Model = m
	next, _ = next.Update(tea.WindowSizeMsg{Width: 140, Height: 34})
	m = next.(Model)

	// Jump to Cert Manager -> Certificate Maps (2 maps in demo).
	next, cmd := m.runPaletteCommand("certmaps")
	m = next.(Model)
	if cmd != nil {
		next, _ = m.Update(cmd())
		m = next.(Model)
	}
	if len(m.filtered) < 2 {
		t.Fatalf("expected >=2 demo certificate maps, got %d", len(m.filtered))
	}

	// Move highlight to 2nd certificate map, press Enter to view its entries.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	secondMap := m.filtered[m.cursor].Name
	if m.cursor != 1 {
		t.Fatalf("expected cursor=1 on second map, got %d", m.cursor)
	}
	next, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if cmd != nil {
		next, _ = m.Update(cmd())
		m = next.(Model)
	}

	// Press Esc to go back to Certificate Maps -> 2nd map must remain highlighted!
	next, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	if cmd != nil {
		next, _ = m.Update(cmd())
		m = next.(Model)
	}
	if m.cursor != 1 || m.filtered[m.cursor].Name != secondMap {
		t.Fatalf("expected Esc to restore cursor=1 (%s), got cursor=%d (%s)", secondMap, m.cursor, m.filtered[m.cursor].Name)
	}

	// Even if cache is cold/expired, stepping up still restores exact selectedID when items reload.
	delete(m.cache, m.cacheKey("certs", "maps"))
	next, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if cmd != nil {
		next, _ = m.Update(cmd())
		m = next.(Model)
	}
	next, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	if cmd == nil {
		t.Fatalf("expected async fetch on cold cache")
	}
	next, _ = m.Update(cmd())
	m = next.(Model)
	if m.cursor != 1 || m.filtered[m.cursor].Name != secondMap {
		t.Fatalf("expected cold-cache Esc to restore cursor=1 (%s), got cursor=%d", secondMap, m.cursor)
	}

	// Switch to tab 1 and back to tab 9 -> still on 2nd map.
	next, _ = m.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: '9', Text: "9"})
	m = next.(Model)
	if m.cursor != 1 || m.filtered[m.cursor].Name != secondMap {
		t.Fatalf("expected tab switch back to restore cursor=1 (%s), got cursor=%d", secondMap, m.cursor)
	}
}

type countingProvider struct {
	id         string
	items      []resource.Item
	calls      atomic.Int32
	blockUntil chan struct{}
	canceled   atomic.Bool
}

func (p *countingProvider) ID() string        { return p.id }
func (p *countingProvider) Name() string      { return p.id }
func (p *countingProvider) Aliases() []string { return nil }
func (p *countingProvider) Columns(string) []resource.Column {
	return []resource.Column{{Title: "NAME", Weight: 1, MinWidth: 8}}
}
func (p *countingProvider) List(ctx context.Context, _ auth.Scope, _ string) ([]resource.Item, error) {
	p.calls.Add(1)
	if p.blockUntil != nil {
		select {
		case <-ctx.Done():
			p.canceled.Store(true)
			return nil, ctx.Err()
		case <-p.blockUntil:
		}
	}
	if p.items != nil {
		return p.items, nil
	}
	return []resource.Item{{ID: p.id + "-1", Name: p.id + "-item", Columns: []string{p.id + "-item"}}}, nil
}
func (p *countingProvider) Describe(context.Context, auth.Scope, resource.Item) (any, error) {
	return nil, nil
}
func (p *countingProvider) Actions(auth.Scope, resource.Item) []resource.Action { return nil }

func TestTabDebounceSkipsIntermediateAPICallsAndCancelsInFlight(t *testing.T) {
	p0 := &countingProvider{id: "gce"}
	p1 := &countingProvider{id: "run", blockUntil: make(chan struct{})}
	p2 := &countingProvider{id: "jobs"}
	p3 := &countingProvider{id: "build"}

	m := NewModel(Config{
		Scope:     auth.Scope{Project: "demo-proj"},
		Providers: []resource.Provider{p0, p1, p2, p3},
	})

	// Rapidly press Tab 3 times: gce -> run -> jobs -> build.
	var next tea.Model = m
	next, _ = next.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	seqRun := m.fetchSeq

	next, _ = next.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	seqJobs := m.fetchSeq

	next, _ = next.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	seqBuild := m.fetchSeq

	// Intermediate debounce ticks from run and jobs must be ignored -> zero API calls!
	next, cmd1 := m.Update(debouncedFetchMsg{seq: seqRun})
	m = next.(Model)
	next, cmd2 := m.Update(debouncedFetchMsg{seq: seqJobs})
	m = next.(Model)
	if cmd1 != nil || cmd2 != nil {
		t.Fatalf("expected stale intermediate debounce ticks to return nil cmd")
	}

	// Only the final tab's debounce tick fires an API call.
	next, cmd3 := m.Update(debouncedFetchMsg{seq: seqBuild})
	m = next.(Model)
	if cmd3 == nil {
		t.Fatalf("expected final tab debounce tick to trigger fetch")
	}
	next, _ = m.Update(cmd3())
	m = next.(Model)
	if p1.calls.Load() != 0 || p2.calls.Load() != 0 || p3.calls.Load() != 1 {
		t.Fatalf("expected calls p1=0 p2=0 p3=1, got p1=%d p2=%d p3=%d", p1.calls.Load(), p2.calls.Load(), p3.calls.Load())
	}

	// Direct jump to p1 starts an in-flight call; switching to p3 immediately cancels p1's context.
	next, cmdInFlight := m.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	m = next.(Model)
	done := make(chan tea.Msg, 1)
	go func() { done <- cmdInFlight() }()

	// Wait briefly until p1.List has started, then switch away to tab 4 (cached p3).
	deadline := time.Now().Add(time.Second)
	for p1.calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	next, cmdCached := m.Update(tea.KeyPressMsg{Code: '4', Text: "4"})
	m = next.(Model)
	if cmdCached != nil {
		t.Fatalf("expected cached p3 to load synchronously without firing a new API call")
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("expected in-flight p1 fetch to be canceled immediately on tab switch")
	}
	if !p1.canceled.Load() {
		t.Fatalf("expected p1 context to be canceled")
	}
}

func TestPaletteAutocompleteAndSelection(t *testing.T) {
	providers, logFetcher := demo.NewProviders()
	m := NewModel(Config{
		Scope:        auth.Scope{Project: "prod-payments-eu", Demo: true},
		Providers:    providers,
		LogFetcher:   logFetcher,
		DemoProjects: demo.Projects(),
	})

	var next tea.Model = m
	next, _ = next.Update(tea.WindowSizeMsg{Width: 140, Height: 34})
	m = next.(Model)

	// Press `:` -> opens autocomplete catalog with all providers + shortcuts.
	next, _ = m.Update(tea.KeyPressMsg{Code: ':', Text: ":"})
	m = next.(Model)
	if m.mode != modePalette || len(m.paletteMatches) < len(providers)+5 {
		t.Fatalf("expected palette matches populated, got mode=%v n=%d", m.mode, len(m.paletteMatches))
	}

	// Type `be` -> top match is `:backends` -> Enter jumps directly to Load Balancing / backends.
	for _, r := range "be" {
		next, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = next.(Model)
	}
	if len(m.paletteMatches) == 0 || m.paletteMatches[0].Cmd != "backends" {
		t.Fatalf("expected top match 'backends' for 'be', got %+v", m.paletteMatches)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.mode != modeBrowse || m.activeProvider().ID() != "lb" || m.activePath() != "backends" {
		t.Fatalf("expected jump to lb/backends, got mode=%v id=%s path=%q", m.mode, m.activeProvider().ID(), m.activePath())
	}

	// Open `:`, type `ce`, Down to second match (`certmaps`), Tab completes input, Enter jumps to certs/maps.
	next, _ = m.Update(tea.KeyPressMsg{Code: ':', Text: ":"})
	m = next.(Model)
	for _, r := range "ce" {
		next, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = next.(Model)
	}
	if len(m.paletteMatches) < 2 || m.paletteMatches[0].Cmd != "certs" || m.paletteMatches[1].Cmd != "certmaps" {
		t.Fatalf("expected certs then certmaps for 'ce', got %+v", m.paletteMatches)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	if m.paletteIn.Value() != "certmaps" {
		t.Fatalf("expected Tab to complete 'certmaps', got %q", m.paletteIn.Value())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.activeProvider().ID() != "certs" || m.activePath() != "maps" {
		t.Fatalf("expected jump to certs/maps, got id=%s path=%q", m.activeProvider().ID(), m.activePath())
	}

	// Alias lookup: `:vm` ranks `:gce` first.
	next, _ = m.Update(tea.KeyPressMsg{Code: ':', Text: ":"})
	m = next.(Model)
	for _, r := range "vm" {
		next, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = next.(Model)
	}
	if len(m.paletteMatches) == 0 || m.paletteMatches[0].Cmd != "gce" {
		t.Fatalf("expected alias 'vm' to match 'gce' first, got %+v", m.paletteMatches)
	}
}

func TestTimezoneToggleLocalAndUTC(t *testing.T) {
	origUTC := resource.UseUTC()
	defer resource.SetUseUTC(origUTC)
	resource.SetUseUTC(false)

	providers, logFetcher := demo.NewProviders()
	m := NewModel(Config{
		Scope:        auth.Scope{Project: "prod-payments-eu", Demo: true},
		Providers:    providers,
		LogFetcher:   logFetcher,
		DemoProjects: demo.Projects(),
	})

	// Press Z in browse -> switches to UTC, updates prompt & adds UTC pill.
	next, _ := m.Update(tea.KeyPressMsg{Code: 'Z', Text: "Z"})
	m = next.(Model)
	if !resource.UseUTC() || m.logRangeIn.Prompt != "range (UTC): " {
		t.Fatalf("expected UTC mode after Z, got utc=%v prompt=%q", resource.UseUTC(), m.logRangeIn.Prompt)
	}

	// Palette `:local` switches back to local time.
	next, _ = m.runPaletteCommand("local")
	m = next.(Model)
	if resource.UseUTC() {
		t.Fatalf("expected :local to disable UTC mode")
	}

	// Palette `:utc` switches to UTC again.
	next, _ = m.runPaletteCommand("utc")
	m = next.(Model)
	if !resource.UseUTC() {
		t.Fatalf("expected :utc to enable UTC mode")
	}
}

func TestWatchModeCycleSilentRefreshAndStatusAlert(t *testing.T) {
	p1 := &countingProvider{
		id: "build",
		items: []resource.Item{
			{ID: "b1", Name: "2a39810c", Status: "WORKING", Columns: []string{"2a39810c", "WORKING"}},
			{ID: "b2", Name: "9fa51005", Status: "SUCCESS", Columns: []string{"9fa51005", "SUCCESS"}},
		},
	}
	p2 := &countingProvider{id: "run"}

	m := NewModel(Config{
		Scope:        auth.Scope{Project: "demo-proj", Demo: true},
		Providers:    []resource.Provider{p1, p2},
		DemoProjects: demo.Projects(),
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 148, Height: 34})
	m = next.(Model)
	if cmd := m.fetchActive(true); cmd != nil {
		next, _ = m.Update(cmd())
		m = next.(Model)
	}

	// `w` cycles 15s -> 30s -> 60s -> OFF.
	for _, want := range []time.Duration{15 * time.Second, 30 * time.Second, 60 * time.Second, 0} {
		next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
		m = next.(Model)
		if m.watchInterval != want {
			t.Fatalf("expected watchInterval=%v, got %v", want, m.watchInterval)
		}
	}

	// Enable custom interval via `:watch 20s`.
	next, _ = m.runPaletteCommand("watch 20s")
	m = next.(Model)
	if m.watchInterval != 20*time.Second {
		t.Fatalf("expected watchInterval=20s, got %v", m.watchInterval)
	}

	// Simulate build transitioning WORKING -> SUCCESS on watch tick.
	p1.items = []resource.Item{
		{ID: "b1", Name: "2a39810c", Status: "SUCCESS", Columns: []string{"2a39810c", "SUCCESS"}},
		{ID: "b2", Name: "9fa51005", Status: "SUCCESS", Columns: []string{"9fa51005", "SUCCESS"}},
	}
	next, cmd := m.Update(watchTickMsg{seq: m.watchSeq})
	m = next.(Model)
	if !m.watchRefreshing || m.loading {
		t.Fatalf("expected silent watchRefreshing=true with loading=false")
	}
	if cmd == nil {
		t.Fatalf("expected watch fetch cmd")
	}
	next, _ = m.Update(cmd())
	m = next.(Model)
	if m.watchRefreshing {
		t.Fatalf("expected watchRefreshing=false after completion")
	}
	if !strings.Contains(m.toastText, "2a39810c: WORKING → SUCCESS") {
		t.Fatalf("expected status transition toast, got %q", m.toastText)
	}
	if m.toastErr {
		t.Fatalf("expected non-error toast for SUCCESS transition")
	}

	// Switching provider stops watch mode cleanly.
	next, _ = m.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	m = next.(Model)
	if m.watchInterval != 0 {
		t.Fatalf("expected watch mode to stop on provider switch, got %v", m.watchInterval)
	}
}
