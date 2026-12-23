package ui

import (
	"strings"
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
