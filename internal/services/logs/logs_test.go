package logs

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	loggingapi "google.golang.org/api/logging/v2"
)

func TestBuildFilter(t *testing.T) {
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)

	got := BuildFilter(`resource.type="cloud_run_revision"`, `"timeout" OR "500"`, "ERROR", time.Hour, now)
	wantParts := []string{
		`(resource.type="cloud_run_revision")`,
		`severity>=ERROR`,
		`timestamp>="2026-12-22T14:00:00Z"`,
		`("timeout" OR "500")`,
	}
	for _, part := range wantParts {
		if !strings.Contains(got, part) {
			t.Fatalf("BuildFilter missing %q in %q", part, got)
		}
	}

	if empty := BuildFilter("", "", "ALL", 0, now); empty != "" {
		t.Fatalf("expected empty filter for ALL/0 window, got %q", empty)
	}
}

func TestParseTimeRangeAndBuildFilterWithRange(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+30*60)
	nowIST := time.Date(2026, 12, 22, 16, 0, 0, 0, ist)

	// Bare local times in IST convert cleanly to UTC for Cloud Logging API.
	tr, err := ParseTimeRange("15:35 .. 15:45", nowIST)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := FormatTimeRange(tr, ist); got != "15:35..15:45" {
		t.Fatalf("FormatTimeRange = %q, want 15:35..15:45", got)
	}
	f := BuildFilterWithRange("", "", "ERROR", time.Hour, tr, nowIST)
	if !strings.Contains(f, `timestamp>="2026-12-22T10:05:00Z"`) || !strings.Contains(f, `timestamp<="2026-12-22T10:15:00Z"`) {
		t.Fatalf("expected IST -> UTC conversion in filter, got %q", f)
	}

	// Explicit RFC3339 Z timestamps are honored verbatim even when local zone is IST.
	trUTC, err := ParseTimeRange("2026-12-22T10:05:00Z .. 2026-12-22T10:15:00Z", nowIST)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !trUTC.From.Equal(tr.From) || !trUTC.To.Equal(tr.To) {
		t.Fatalf("expected explicit UTC to equal IST equivalent: got %+v vs %+v", trUTC, tr)
	}

	// Date + time start, time-only end inherits start date in caller's timezone.
	tr2, err := ParseTimeRange("2026-12-20 08:30 to 09:45", nowIST)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tr2.To.Format(time.RFC3339) != "2026-12-20T04:15:00Z" {
		t.Fatalf("expected 09:45 IST -> 04:15Z, got %v", tr2.To)
	}

	// Reversed bounds rejected.
	if _, err := ParseTimeRange("11:00 .. 10:00", nowIST); err == nil {
		t.Fatalf("expected error for reversed range")
	}

	// ShortName strips full path on cloud_run_revision audit log labels.
	if r := formatMonitoredResource(&loggingapi.MonitoredResource{
		Type:   "cloud_run_revision",
		Labels: map[string]string{"service_name": "projects/p/locations/us-central1/services/my-svc"},
	}); r != "run:my-svc" {
		t.Fatalf("expected run:my-svc, got %q", r)
	}
}

func TestFormatMonitoredResourceAndExtractMessage(t *testing.T) {
	if r := formatMonitoredResource(&loggingapi.MonitoredResource{
		Type:   "cloud_run_job",
		Labels: map[string]string{"job_name": "nightly-etl"},
	}); r != "job:nightly-etl" {
		t.Fatalf("unexpected job resource: %q", r)
	}

	if r := formatMonitoredResource(&loggingapi.MonitoredResource{
		Type:   "build",
		Labels: map[string]string{"build_id": "a91f4c02-7b21-4d19"},
	}); r != "build:a91f4c02" {
		t.Fatalf("unexpected build resource: %q", r)
	}

	protoRaw, _ := json.Marshal(map[string]any{
		"methodName":   "google.cloud.run.v2.Services.UpdateService",
		"resourceName": "projects/p/locations/asia-south1/services/checkout-api",
		"authenticationInfo": map[string]any{
			"principalEmail": "dev@example.com",
		},
	})
	msg := extractMessage(&loggingapi.LogEntry{ProtoPayload: protoRaw})
	if !strings.Contains(msg, "UpdateService") || !strings.Contains(msg, "checkout-api") || !strings.Contains(msg, "dev@example.com") {
		t.Fatalf("unexpected ProtoPayload message: %q", msg)
	}

	httpMsg := extractMessage(&loggingapi.LogEntry{
		HttpRequest: &loggingapi.HttpRequest{
			RequestMethod: "POST",
			Status:        503,
			Latency:       "0.142s",
			RequestUrl:    "/v1/orders",
		},
	})
	if httpMsg != "POST 503 0.142s /v1/orders" {
		t.Fatalf("unexpected HTTP message: %q", httpMsg)
	}
}
