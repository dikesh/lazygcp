package logs

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	loggingapi "google.golang.org/api/logging/v2"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
)

// Entry is a normalized Cloud Logging entry rendered in both the live log tailer and :logs view.
type Entry struct {
	Timestamp string
	Severity  string
	Resource  string
	Message   string
	InsertID  string
	Raw       any
}

// Fetcher retrieves Cloud Logging entries for a project and filter expression.
type Fetcher interface {
	Fetch(ctx context.Context, scope auth.Scope, filter string, pageSize int64) ([]Entry, error)
}

type APIFetcher struct {
	factory *auth.ClientFactory
}

func NewFetcher(factory *auth.ClientFactory) *APIFetcher {
	return &APIFetcher{factory: factory}
}

func (f *APIFetcher) Fetch(ctx context.Context, scope auth.Scope, filter string, pageSize int64) ([]Entry, error) {
	if scope.Project == "" {
		return nil, fmt.Errorf("no active GCP project; press `p` to select a project")
	}
	if pageSize <= 0 {
		pageSize = 60
	}
	opts, err := f.factory.Options(ctx, scope)
	if err != nil {
		return nil, err
	}
	svc, err := loggingapi.NewService(ctx, opts...)
	if err != nil {
		return nil, err
	}

	req := &loggingapi.ListLogEntriesRequest{
		ResourceNames: []string{"projects/" + scope.Project},
		Filter:        filter,
		OrderBy:       "timestamp desc",
		PageSize:      pageSize,
	}
	resp, err := svc.Entries.List(req).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	// Reverse into chronological order (oldest -> newest) for natural tail reading.
	entries := make([]Entry, 0, len(resp.Entries))
	for i := len(resp.Entries) - 1; i >= 0; i-- {
		e := resp.Entries[i]
		entries = append(entries, Entry{
			Timestamp: e.Timestamp,
			Severity:  normalizeSeverity(e.Severity),
			Resource:  formatMonitoredResource(e.Resource),
			Message:   extractMessage(e),
			InsertID:  e.InsertId,
			Raw:       e,
		})
	}
	return entries, nil
}

// Provider exposes recent project-wide Cloud Logging entries as a top-level :logs tab.
type Provider struct {
	fetcher Fetcher
}

func NewProvider(fetcher Fetcher) *Provider {
	return &Provider{fetcher: fetcher}
}

func (p *Provider) ID() string        { return "logs" }
func (p *Provider) Name() string      { return "Cloud Logging" }
func (p *Provider) Aliases() []string { return []string{"log", "logging"} }

func (p *Provider) Columns(_ string) []resource.Column {
	return []resource.Column{
		{Title: "TIMESTAMP", MinWidth: 19, Weight: 2},
		{Title: "SEV", MinWidth: 7, Weight: 1},
		{Title: "RESOURCE", MinWidth: 18, Weight: 2},
		{Title: "MESSAGE", MinWidth: 32, Weight: 6},
	}
}

func (p *Provider) List(ctx context.Context, scope auth.Scope, _ string) ([]resource.Item, error) {
	entries, err := p.fetcher.Fetch(ctx, scope, "severity>=INFO", 80)
	if err != nil {
		return nil, err
	}
	items := make([]resource.Item, 0, len(entries))
	// Show newest first in table view.
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		ts := ShortTimestamp(e.Timestamp)
		items = append(items, resource.Item{
			ID:         e.InsertID + "@" + e.Timestamp,
			Name:       e.Resource,
			Location:   ts,
			Status:     e.Severity,
			StatusTone: SeverityTone(e.Severity),
			Columns:    []string{ts, e.Severity, e.Resource, oneLine(e.Message)},
			Summary: []resource.Field{
				{Key: "Time", Value: e.Timestamp},
				{Key: "Severity", Value: e.Severity},
				{Key: "Resource", Value: e.Resource},
				{Key: "Message", Value: e.Message},
			},
			LogFilter: "severity>=INFO",
			GcloudCmd: []string{"gcloud", "logging", "read", "severity>=INFO", "--project=" + scope.Project, "--limit=50"},
			Raw:       e.Raw,
		})
	}
	return items, nil
}

func (p *Provider) Describe(_ context.Context, _ auth.Scope, item resource.Item) (any, error) {
	return item.Raw, nil
}

func (p *Provider) Actions(_ auth.Scope, item resource.Item) []resource.Action {
	return []resource.Action{
		{
			Key:   "c",
			Label: "Copy log message",
			Kind:  resource.ActionRead,
			Run: func(_ context.Context, _ auth.Scope, it resource.Item) (resource.ActionResult, error) {
				msg := it.Name
				if len(it.Columns) >= 4 {
					msg = it.Columns[3]
				}
				return resource.ActionResult{Clipboard: msg, Message: "Copied log line"}, nil
			},
		},
	}
}

func SeverityTone(sev string) resource.StatusTone {
	switch strings.ToUpper(sev) {
	case "ERROR", "CRITICAL", "ALERT", "EMERGENCY":
		return resource.ToneErr
	case "WARNING", "WARN":
		return resource.ToneWarn
	case "INFO", "NOTICE":
		return resource.ToneOK
	default:
		return resource.ToneMuted
	}
}

func ShortTimestamp(ts string) string {
	if len(ts) >= 19 {
		return strings.ReplaceAll(ts[:19], "T", " ")
	}
	return ts
}

func normalizeSeverity(sev string) string {
	if sev == "" {
		return "DEFAULT"
	}
	return strings.ToUpper(sev)
}

func formatMonitoredResource(r *loggingapi.MonitoredResource) string {
	if r == nil {
		return "-"
	}
	for _, k := range []string{"service_name", "instance_id", "cluster_name", "bucket_name", "container_name"} {
		if v := r.Labels[k]; v != "" {
			return r.Type + ":" + v
		}
	}
	return r.Type
}

func extractMessage(e *loggingapi.LogEntry) string {
	if e.TextPayload != "" {
		return e.TextPayload
	}
	if len(e.JsonPayload) > 0 {
		var m map[string]any
		if err := json.Unmarshal(e.JsonPayload, &m); err == nil {
			for _, k := range []string{"message", "msg", "error", "event"} {
				if v, ok := m[k]; ok {
					return fmt.Sprint(v)
				}
			}
		}
		return string(e.JsonPayload)
	}
	if e.HttpRequest != nil {
		return fmt.Sprintf("%s %s -> %d (%s)", e.HttpRequest.RequestMethod, e.HttpRequest.RequestUrl, e.HttpRequest.Status, e.HttpRequest.Latency)
	}
	return "(structured entry)"
}

func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}
