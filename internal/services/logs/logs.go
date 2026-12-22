package logs

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	loggingapi "google.golang.org/api/logging/v2"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
)

// Entry is a normalized Cloud Logging entry rendered in both the Log Explorer and :logs view.
type Entry struct {
	Timestamp string
	Severity  string
	Resource  string
	Message   string
	InsertID  string
	Raw       any
}

// Query configures a server-side Cloud Logging Entries.List call.
type Query struct {
	Filter    string
	PageSize  int64
	PageToken string
}

// Page is one newest-first page of Cloud Logging entries with an optional continuation token.
type Page struct {
	Entries       []Entry
	NextPageToken string
}

// Fetcher retrieves paginated Cloud Logging entries for a project.
type Fetcher interface {
	FetchPage(ctx context.Context, scope auth.Scope, q Query) (Page, error)
}

type APIFetcher struct {
	factory *auth.ClientFactory
}

func NewFetcher(factory *auth.ClientFactory) *APIFetcher {
	return &APIFetcher{factory: factory}
}

func (f *APIFetcher) FetchPage(ctx context.Context, scope auth.Scope, q Query) (Page, error) {
	if scope.Project == "" {
		return Page{}, fmt.Errorf("no active GCP project; press `p` to select a project")
	}
	pageSize := q.PageSize
	if pageSize <= 0 {
		pageSize = 60
	}
	opts, err := f.factory.Options(ctx, scope)
	if err != nil {
		return Page{}, err
	}
	svc, err := loggingapi.NewService(ctx, opts...)
	if err != nil {
		return Page{}, err
	}

	req := &loggingapi.ListLogEntriesRequest{
		ResourceNames: []string{"projects/" + scope.Project},
		Filter:        q.Filter,
		OrderBy:       "timestamp desc",
		PageSize:      pageSize,
		PageToken:     q.PageToken,
	}
	resp, err := svc.Entries.List(req).Context(ctx).Do()
	if err != nil {
		return Page{}, err
	}

	entries := make([]Entry, 0, len(resp.Entries))
	for _, e := range resp.Entries {
		entries = append(entries, Entry{
			Timestamp: e.Timestamp,
			Severity:  normalizeSeverity(e.Severity),
			Resource:  formatMonitoredResource(e.Resource),
			Message:   extractMessage(e),
			InsertID:  e.InsertId,
			Raw:       e,
		})
	}
	return Page{
		Entries:       entries,
		NextPageToken: resp.NextPageToken,
	}, nil
}

// TimeRange represents an explicit UTC timestamp window [From, To] (either bound optional).
type TimeRange struct {
	From time.Time
	To   time.Time
}

func (tr TimeRange) IsZero() bool {
	return tr.From.IsZero() && tr.To.IsZero()
}

// ParseTimeRange parses human-friendly timestamp ranges in now's timezone (time.Local in the UI),
// converting to UTC for Cloud Logging API queries. Explicit RFC3339 offsets (Z, +05:30) are honored.
// Examples:
//   - "15:35 .. 15:45" (today in local timezone)
//   - "2026-12-22 15:35 .. 2026-12-22 15:45"
//   - "2026-12-22 15:35 to 15:50" (end inherits start's local date)
//   - "2026-12-22T10:05:00Z .. 2026-12-22T10:15:00Z" (explicit UTC)
//   - "15:35 .." or ".. 15:45" (open-ended)
func ParseTimeRange(expr string, now time.Time) (TimeRange, error) {
	s := strings.TrimSpace(expr)
	if s == "" {
		return TimeRange{}, nil
	}

	var left, right string
	switch {
	case strings.Contains(s, ".."):
		parts := strings.SplitN(s, "..", 2)
		left, right = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	case strings.Contains(strings.ToLower(s), " to "):
		idx := strings.Index(strings.ToLower(s), " to ")
		left, right = strings.TrimSpace(s[:idx]), strings.TrimSpace(s[idx+4:])
	case strings.Contains(s, ","):
		parts := strings.SplitN(s, ",", 2)
		left, right = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	default:
		return TimeRange{}, fmt.Errorf("use `from .. to` (e.g. `15:30 .. 15:45` or `2026-12-22 15:30 .. 15:45`)")
	}

	if left == "" && right == "" {
		return TimeRange{}, fmt.Errorf("provide at least a start or end timestamp")
	}

	loc := now.Location()
	if loc == nil {
		loc = time.Local
	}
	ref := now.In(loc)
	var tr TimeRange
	var err error
	if left != "" {
		tr.From, err = parseBound(left, ref, loc)
		if err != nil {
			return TimeRange{}, fmt.Errorf("invalid start time %q: %w", left, err)
		}
		ref = tr.From.In(loc)
	}
	if right != "" {
		tr.To, err = parseBound(right, ref, loc)
		if err != nil {
			return TimeRange{}, fmt.Errorf("invalid end time %q: %w", right, err)
		}
	}
	if !tr.From.IsZero() && !tr.To.IsZero() && tr.From.After(tr.To) {
		return TimeRange{}, fmt.Errorf("start time must be before end time")
	}
	return tr, nil
}

func parseBound(s string, ref time.Time, loc *time.Location) (time.Time, error) {
	// RFC3339 (with explicit Z or timezone offset)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	// Date + time in caller's timezone
	for _, layout := range []string{
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02",
	} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t.UTC(), nil
		}
	}
	// Time-only (inherits ref date in caller's timezone)
	for _, layout := range []string{"15:04:05", "15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			y, m, d := ref.In(loc).Date()
			return time.Date(y, m, d, t.Hour(), t.Minute(), t.Second(), 0, loc).UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("expected HH:MM, YYYY-MM-DD HH:MM, or RFC3339")
}

// FormatTimeRange produces a compact label in loc (defaults to time.Local).
func FormatTimeRange(tr TimeRange, loc *time.Location) string {
	if tr.IsZero() {
		return ""
	}
	if loc == nil {
		loc = time.Local
	}
	fromL := tr.From.In(loc)
	toL := tr.To.In(loc)
	sameDay := !tr.From.IsZero() && !tr.To.IsZero() && fromL.Format("2006-01-02") == toL.Format("2006-01-02")
	fmtTime := func(t time.Time, short bool) string {
		if t.IsZero() {
			return ""
		}
		u := t.In(loc)
		if short {
			if u.Second() != 0 {
				return u.Format("15:04:05")
			}
			return u.Format("15:04")
		}
		if u.Second() != 0 {
			return u.Format("2006-01-02 15:04:05")
		}
		return u.Format("2006-01-02 15:04")
	}
	if sameDay {
		return fmtTime(tr.From, true) + ".." + fmtTime(tr.To, true)
	}
	return fmtTime(tr.From, false) + ".." + fmtTime(tr.To, false)
}

// BuildFilter composes a Cloud Logging filter expression from a resource scope,
// optional user query, minimum severity, and lookback window.
func BuildFilter(baseFilter, extraQuery, minSeverity string, window time.Duration, now time.Time) string {
	return BuildFilterWithRange(baseFilter, extraQuery, minSeverity, window, TimeRange{}, now)
}

// BuildFilterWithRange composes a Cloud Logging filter expression; an explicit TimeRange
// takes precedence over the relative lookback window.
func BuildFilterWithRange(baseFilter, extraQuery, minSeverity string, window time.Duration, tr TimeRange, now time.Time) string {
	var parts []string
	if b := strings.TrimSpace(baseFilter); b != "" {
		parts = append(parts, "("+b+")")
	}
	if sev := strings.ToUpper(strings.TrimSpace(minSeverity)); sev != "" && sev != "ALL" {
		parts = append(parts, "severity>="+sev)
	}
	if !tr.IsZero() {
		if !tr.From.IsZero() {
			parts = append(parts, fmt.Sprintf(`timestamp>="%s"`, tr.From.UTC().Format(time.RFC3339)))
		}
		if !tr.To.IsZero() {
			parts = append(parts, fmt.Sprintf(`timestamp<="%s"`, tr.To.UTC().Format(time.RFC3339)))
		}
	} else if window > 0 {
		since := now.UTC().Add(-window).Format(time.RFC3339)
		parts = append(parts, fmt.Sprintf(`timestamp>="%s"`, since))
	}
	if ex := strings.TrimSpace(extraQuery); ex != "" {
		parts = append(parts, "("+ex+")")
	}
	return strings.Join(parts, " AND ")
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
	filter := BuildFilter("", "", "INFO", time.Hour, time.Now())
	page, err := p.fetcher.FetchPage(ctx, scope, Query{Filter: filter, PageSize: 80})
	if err != nil {
		return nil, err
	}
	items := make([]resource.Item, 0, len(page.Entries))
	for _, e := range page.Entries {
		ts := ShortTimestamp(e.Timestamp)
		items = append(items, resource.Item{
			ID:         e.InsertID + "@" + e.Timestamp,
			Name:       e.Resource,
			Location:   ts,
			Status:     e.Severity,
			StatusTone: SeverityTone(e.Severity),
			Columns:    []string{ts, e.Severity, e.Resource, OneLine(e.Message)},
			Summary: []resource.Field{
				{Key: "Time", Value: e.Timestamp},
				{Key: "Severity", Value: e.Severity},
				{Key: "Resource", Value: e.Resource},
				{Key: "Message", Value: OneLine(e.Message)},
			},
			LogFilter: "",
			GcloudCmd: []string{"gcloud", "logging", "read", filter, "--project=" + scope.Project, "--limit=60"},
			Raw:       e.Raw,
		})
	}
	return items, nil
}

func (p *Provider) Describe(_ context.Context, _ auth.Scope, item resource.Item) (any, error) {
	return item.Raw, nil
}

func (p *Provider) Actions(_ auth.Scope, _ resource.Item) []resource.Action {
	return nil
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
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, ts); err == nil {
			return t.In(time.Local).Format("2006-01-02 15:04:05")
		}
	}
	if len(ts) >= 19 {
		return strings.ReplaceAll(ts[:19], "T", " ")
	}
	return ts
}

func OneLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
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
	switch r.Type {
	case "cloud_run_revision":
		if v := r.Labels["service_name"]; v != "" {
			return "run:" + resource.ShortName(v)
		}
	case "cloud_run_job":
		if v := r.Labels["job_name"]; v != "" {
			return "job:" + resource.ShortName(v)
		}
	case "build":
		if v := r.Labels["build_id"]; v != "" {
			if len(v) > 8 {
				v = v[:8]
			}
			return "build:" + v
		}
	case "gce_instance":
		if v := r.Labels["instance_id"]; v != "" {
			return "gce:" + v
		}
	case "k8s_container", "k8s_pod", "gke_cluster":
		for _, k := range []string{"container_name", "pod_name", "cluster_name"} {
			if v := r.Labels[k]; v != "" {
				return "gke:" + v
			}
		}
	case "gcs_bucket":
		if v := r.Labels["bucket_name"]; v != "" {
			return "gcs:" + v
		}
	case "cloudsql_database":
		if v := r.Labels["database_id"]; v != "" {
			return "sql:" + v
		}
	}
	for _, k := range []string{"service_name", "job_name", "build_id", "instance_id", "cluster_name", "bucket_name", "container_name"} {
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
			for _, k := range []string{"message", "msg", "error", "err", "event", "log", "text"} {
				if v, ok := m[k]; ok {
					s := strings.TrimSpace(fmt.Sprint(v))
					if s != "" {
						return s
					}
				}
			}
		}
		return string(e.JsonPayload)
	}
	if len(e.ProtoPayload) > 0 {
		if msg := formatProtoPayload(e.ProtoPayload); msg != "" {
			return msg
		}
	}
	if e.HttpRequest != nil {
		return formatHTTPRequest(e.HttpRequest)
	}
	if e.LogName != "" {
		return "(" + resource.ShortName(e.LogName) + ")"
	}
	return "(empty entry)"
}

func formatProtoPayload(raw []byte) string {
	var p struct {
		MethodName         string `json:"methodName"`
		ResourceName       string `json:"resourceName"`
		AuthenticationInfo struct {
			PrincipalEmail string `json:"principalEmail"`
		} `json:"authenticationInfo"`
		Status struct {
			Message string `json:"message"`
		} `json:"status"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return ""
	}
	var parts []string
	if p.MethodName != "" {
		parts = append(parts, p.MethodName)
	}
	if p.ResourceName != "" {
		parts = append(parts, resource.ShortName(p.ResourceName))
	}
	if p.AuthenticationInfo.PrincipalEmail != "" {
		parts = append(parts, "by "+p.AuthenticationInfo.PrincipalEmail)
	}
	if p.Status.Message != "" {
		parts = append(parts, "— "+p.Status.Message)
	}
	return strings.Join(parts, " ")
}

func formatHTTPRequest(h *loggingapi.HttpRequest) string {
	method := h.RequestMethod
	if method == "" {
		method = "HTTP"
	}
	if h.Latency != "" {
		return fmt.Sprintf("%s %d %s %s", method, h.Status, h.Latency, h.RequestUrl)
	}
	return fmt.Sprintf("%s %d %s", method, h.Status, h.RequestUrl)
}
