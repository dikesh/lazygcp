package ui

import (
	"strings"
	"testing"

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

func TestCopyPickerAndDescribeSearchYank(t *testing.T) {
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

	// Press `c` to open Copy Value Picker.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
	m = next.(Model)
	if m.mode != modeCopy {
		t.Fatalf("expected modeCopy, got %v", m.mode)
	}
	// Secret value must be masked in rendered modal by default.
	modalOut := m.View().Content
	if strings.Contains(modalOut, "sk_live_demo_99887766") {
		t.Fatalf("sensitive env value leaked unmasked in copy modal")
	}

	// Filter to STRIPE_API_KEY and confirm toast does NOT echo secret value.
	m.copyInput.SetValue("stripe")
	m.filterCopyFields()
	if len(m.copyFiltered) != 1 || m.copyFiltered[0].Key != "env:STRIPE_API_KEY" {
		t.Fatalf("expected env:STRIPE_API_KEY match, got %+v", m.copyFiltered)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.mode != modeBrowse {
		t.Fatalf("expected modeBrowse after Enter in copy modal")
	}
	if strings.Contains(m.toastText, "sk_live_demo") {
		t.Fatalf("sensitive value leaked in toast: %q", m.toastText)
	}

	// Open Describe YAML, load it, search for DB_HOST, move down to its value line, and yank value.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	m = next.(Model)
	raw, hi, err := FormatYAML(runItems[0].Raw, m.th)
	if err != nil {
		t.Fatal(err)
	}
	next, _ = m.Update(describeLoadedMsg{title: "Cloud Run / checkout-api", raw: raw, body: hi})
	m = next.(Model)

	// Search for "10.128.4.10"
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
	// Yank just the value on the current line (`y`).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	if !strings.Contains(m.toastText, "10.128.4.10") {
		t.Fatalf("expected toast confirming yanked value 10.128.4.10, got %q", m.toastText)
	}
}
