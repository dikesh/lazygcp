package cloudbuild

import (
	"strings"
	"testing"

	cbapi "google.golang.org/api/cloudbuild/v1"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
)

func TestBuildMappingAndActions(t *testing.T) {
	scope := auth.Scope{Project: "demo-proj"}
	b := &cbapi.Build{
		Id:         "a91f4c02-7b21-4d19-8a01-9c22f1000001",
		Name:       "projects/demo-proj/locations/asia-south1/builds/a91f4c02-7b21-4d19-8a01-9c22f1000001",
		Status:     "WORKING",
		CreateTime: "2026-12-22T14:40:00Z",
		StartTime:  "2026-12-22T14:40:05Z",
		LogUrl:     "https://console.cloud.google.com/cloud-build/builds/a91f4c02",
		Substitutions: map[string]string{
			"REPO_NAME":    "checkout-api",
			"BRANCH_NAME":  "main",
			"TRIGGER_NAME": "deploy-checkout",
		},
	}

	it := buildToItem(scope, b)
	if it.Name != "a91f4c02" || it.Location != "asia-south1" {
		t.Fatalf("unexpected id/location: %q / %q", it.Name, it.Location)
	}
	if it.Columns[1] != "checkout-api@main" {
		t.Fatalf("expected source checkout-api@main, got %q", it.Columns[1])
	}
	if it.StatusTone != resource.ToneWarn {
		t.Fatalf("expected ToneWarn for WORKING, got %v", it.StatusTone)
	}
	cmdStr := resource.FormatCommand(it.GcloudCmd)
	if !strings.Contains(cmdStr, "--region=asia-south1") {
		t.Fatalf("expected regional gcloud command, got %q", cmdStr)
	}

	p := New(nil)
	keys := make(map[string]bool)
	for _, a := range p.Actions(scope, it) {
		keys[a.Key] = true
	}
	if !keys["o"] || !keys["R"] || !keys["x"] {
		t.Fatalf("expected working build actions o, R, x; got %+v", keys)
	}

	// Completed global build should omit --region and omit [x] cancel.
	done := &cbapi.Build{
		Id:         "7d33e811-1c02-4a88-9b12-1e88a2000002",
		Status:     "SUCCESS",
		StartTime:  "2026-12-22T12:00:00Z",
		FinishTime: "2026-12-22T12:02:15Z",
		Images:     []string{"gcr.io/demo-proj/api:latest"},
	}
	dit := buildToItem(scope, done)
	if dit.Columns[3] != "2m15s" {
		t.Fatalf("expected duration 2m15s, got %q", dit.Columns[3])
	}
	if strings.Contains(resource.FormatCommand(dit.GcloudCmd), "--region=") {
		t.Fatalf("global build should not pass --region: %v", dit.GcloudCmd)
	}
	for _, a := range p.Actions(scope, dit) {
		if a.Key == "x" {
			t.Fatalf("completed build should not expose [x] cancel action")
		}
	}
}
