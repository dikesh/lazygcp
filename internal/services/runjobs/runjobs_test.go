package runjobs

import (
	"strings"
	"testing"

	runv1 "google.golang.org/api/run/v1"
	runapi "google.golang.org/api/run/v2"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
)

func TestJobAndExecutionMapping(t *testing.T) {
	scope := auth.Scope{Project: "demo-proj"}
	job := &runapi.GoogleCloudRunV2Job{
		Name:           "projects/demo-proj/locations/asia-south1/jobs/nightly-etl",
		ExecutionCount: 14,
		UpdateTime:     "2026-12-22T06:00:02Z",
		LatestCreatedExecution: &runapi.GoogleCloudRunV2ExecutionReference{
			Name:             "projects/demo-proj/locations/asia-south1/jobs/nightly-etl/executions/nightly-etl-9ab12",
			CompletionStatus: "EXECUTION_SUCCEEDED",
			CreateTime:       "2026-12-22T06:00:02Z",
		},
	}

	it := jobToItem(scope, job)
	if !it.IsContainer || it.NextPath != job.Name {
		t.Fatalf("expected drillable job item, got container=%v next=%q", it.IsContainer, it.NextPath)
	}
	if it.Columns[2] != "9ab12" {
		t.Fatalf("expected trimmed last exec '9ab12', got %q", it.Columns[2])
	}
	if it.Status != "SUCCEEDED" || it.StatusTone != resource.ToneOK {
		t.Fatalf("unexpected job status: %s (%v)", it.Status, it.StatusTone)
	}

	p := New(nil)
	if p.ParentPath(it.NextPath) != "" {
		t.Fatalf("expected job drill-down ParentPath to return root")
	}
	if p.FormatPath(it.NextPath) != "executions: nightly-etl" {
		t.Fatalf("unexpected FormatPath: %q", p.FormatPath(it.NextPath))
	}

	execObj := &runapi.GoogleCloudRunV2Execution{
		Name:           "projects/demo-proj/locations/asia-south1/jobs/nightly-etl/executions/nightly-etl-9ab12",
		Job:            job.Name,
		TaskCount:      4,
		SucceededCount: 2,
		RunningCount:   2,
		StartTime:      "2026-12-22T06:00:02Z",
	}
	eit := executionToItem(scope, execObj)
	if eit.Status != "RUNNING" || eit.StatusTone != resource.ToneWarn {
		t.Fatalf("expected RUNNING execution, got %s (%v)", eit.Status, eit.StatusTone)
	}
	if !strings.Contains(eit.LogFilter, `execution_name"="nightly-etl-9ab12"`) {
		t.Fatalf("unexpected execution LogFilter: %q", eit.LogFilter)
	}

	actions := p.Actions(scope, eit)
	hasCancel := false
	for _, a := range actions {
		if a.Key == "x" {
			hasCancel = true
		}
	}
	if !hasCancel {
		t.Fatalf("expected running execution to expose [x] cancel action")
	}
}

func TestV1JobToItemBuildsCanonicalV2Name(t *testing.T) {
	scope := auth.Scope{Project: "demo-proj"}
	j := &runv1.Job{
		Metadata: &runv1.ObjectMeta{
			Name:              "nightly-etl",
			CreationTimestamp: "2026-12-20T05:00:00Z",
			Labels:            map[string]string{"cloud.googleapis.com/location": "asia-south1"},
			Annotations:       map[string]string{"run.googleapis.com/lastModifier": "dev@example.com"},
		},
		Status: &runv1.JobStatus{
			ExecutionCount: 7,
			LatestCreatedExecution: &runv1.ExecutionReference{
				Name:              "nightly-etl-x1y2z",
				CompletionStatus:  "EXECUTION_FAILED",
				CreationTimestamp: "2026-12-22T06:00:00Z",
			},
		},
	}

	it := v1JobToItem(scope, j)
	wantID := "projects/demo-proj/locations/asia-south1/jobs/nightly-etl"
	if it.ID != wantID || it.NextPath != wantID {
		t.Fatalf("expected canonical v2 name %q, got id=%q next=%q", wantID, it.ID, it.NextPath)
	}
	if it.Columns[2] != "x1y2z" || it.Status != "FAILED" || it.StatusTone != resource.ToneErr {
		t.Fatalf("unexpected v1 job mapping: cols=%v status=%s tone=%v", it.Columns, it.Status, it.StatusTone)
	}
}
