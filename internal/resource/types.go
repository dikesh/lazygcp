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

// Field is a key-value pair rendered in the right-hand inspector pane.
type Field struct {
	Key   string
	Value string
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

// Provider is implemented by each GCP service (Compute, Cloud Run, Jobs, Build, GCS, GKE, Logs).
type Provider interface {
	ID() string
	Name() string
	Aliases() []string
	Columns(path string) []Column
	List(ctx context.Context, scope auth.Scope, path string) ([]Item, error)
	Describe(ctx context.Context, scope auth.Scope, item Item) (any, error)
	Actions(scope auth.Scope, item Item) []Action
}

// PathNavigator is optionally implemented by drillable providers (e.g. GCS, Cloud Run Jobs)
// to customize stepping up a level and formatting the breadcrumb badge.
type PathNavigator interface {
	ParentPath(path string) string
	FormatPath(path string) string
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
