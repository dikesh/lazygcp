package resource

import (
	"context"
	"os/exec"
	"strings"

	"github.com/dikesh/lazygcp/internal/auth"
)

// StatusTone drives semantic coloring for status cells and badges.
type StatusTone int

const (
	ToneMuted StatusTone = iota
	ToneOK
	ToneWarn
	ToneErr
)

// Column describes one table column rendered for a resource provider.
type Column struct {
	Title    string
	MinWidth int
	Weight   int // proportional share of remaining table width
}

// Field is a key-value pair rendered in the right-hand inspector pane or copy picker.
type Field struct {
	Key       string
	Value     string
	Sensitive bool // masks preview in copy picker while still copying raw Value
}

// Item is the normalized row model returned by every GCP service provider.
type Item struct {
	ID          string
	Name        string
	Location    string
	Status      string
	StatusTone  StatusTone
	Columns     []string
	Summary     []Field
	CopyFields  []Field  // extra service-specific copyable fields (e.g. Cloud Run env vars, labels)
	LogFilter   string   // Cloud Logging filter expression for `[l]` live tail
	GcloudCmd   []string // default equivalent gcloud command shown in footer
	Raw         any      // optional raw SDK object for instant Describe fallback
	Meta        map[string]string
	IsContainer bool   // true for drillable entries (e.g. GCS bucket or prefix)
	NextPath    string // drill-down path passed to ListPath
}

// ActionKind controls safety guardrails and execution mode.
type ActionKind int

const (
	ActionRead        ActionKind = iota // safe local/read op (copy, open URL)
	ActionExec                          // suspends TUI via tea.ExecProcess (ssh, kubectl)
	ActionMutate                        // state change with simple confirmation
	ActionDestructive                   // requires typing resource name to confirm
)

// ActionResult is returned by non-exec Actions after running asynchronously.
type ActionResult struct {
	Message   string
	Clipboard string
	Refresh   bool
}

// Action defines a single-key operation on a selected resource Item.
type Action struct {
	Key       string
	Label     string
	Kind      ActionKind
	GcloudCmd func(scope auth.Scope, item Item) []string
	ExecCmd   func(scope auth.Scope, item Item) *exec.Cmd // used when Kind == ActionExec
	Run       func(ctx context.Context, scope auth.Scope, item Item) (ActionResult, error)
}

// Provider is implemented by each GCP service (Compute, Cloud Run, GCS, GKE, Logs).
type Provider interface {
	ID() string
	Name() string
	Aliases() []string
	Columns(path string) []Column
	List(ctx context.Context, scope auth.Scope, path string) ([]Item, error)
	Describe(ctx context.Context, scope auth.Scope, item Item) (any, error)
	Actions(scope auth.Scope, item Item) []Action
}

// FormatCommand renders a command slice into a clean shell-copyable string.
func FormatCommand(args []string) string {
	if len(args) == 0 {
		return ""
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		if strings.ContainsAny(a, " \t'\"$&|;<>()*?") {
			quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		} else {
			quoted[i] = a
		}
	}
	return strings.Join(quoted, " ")
}

// ShortName extracts the last path segment from a GCP resource URL or full name.
func ShortName(full string) string {
	if idx := strings.LastIndex(full, "/"); idx >= 0 && idx+1 < len(full) {
		return full[idx+1:]
	}
	return full
}

var sensitiveKeyTokens = []string{
	"SECRET", "TOKEN", "PASSWORD", "PASSWD", "API_KEY", "APIKEY",
	"PRIVATE_KEY", "CREDENTIAL", "AUTH_KEY", "ACCESS_KEY", "CLIENT_SECRET",
}

// IsSensitiveKey reports whether a field or env-var key name likely holds a secret.
func IsSensitiveKey(key string) bool {
	upper := strings.ToUpper(key)
	for _, tok := range sensitiveKeyTokens {
		if strings.Contains(upper, tok) {
			return true
		}
	}
	return false
}

// CollectCopyFields builds a deduplicated list of all copyable key/value fields for an Item.
func CollectCopyFields(item Item) []Field {
	var out []Field
	seen := make(map[string]struct{})
	add := func(k, v string, sensitive bool) {
		v = strings.TrimSpace(v)
		if v == "" || v == "-" {
			return
		}
		dedup := k + "\x00" + v
		if _, exists := seen[dedup]; exists {
			return
		}
		seen[dedup] = struct{}{}
		if !sensitive && IsSensitiveKey(k) {
			sensitive = true
		}
		out = append(out, Field{Key: k, Value: v, Sensitive: sensitive})
	}

	add("Name", item.Name, false)
	add("Location", item.Location, false)
	if item.ID != "" && item.ID != item.Name {
		add("ID", item.ID, false)
	}
	for _, f := range item.Summary {
		add(f.Key, f.Value, f.Sensitive)
	}
	for _, f := range item.CopyFields {
		add(f.Key, f.Value, f.Sensitive)
	}
	if len(item.GcloudCmd) > 0 {
		add("gcloud cmd", FormatCommand(item.GcloudCmd), false)
	}
	return out
}
