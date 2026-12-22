package ui

import (
	"fmt"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
)

func TestParseGCPErrorServiceDisabled(t *testing.T) {
	gerr := &googleapi.Error{
		Code:    403,
		Message: "Kubernetes Engine API has not been used in project billing-project-271011 before or it is disabled.",
		Errors:  []googleapi.ErrorItem{{Reason: "accessNotConfigured"}},
		Details: []any{
			map[string]any{
				"@type":  "type.googleapis.com/google.rpc.ErrorInfo",
				"reason": "SERVICE_DISABLED",
				"metadata": map[string]any{
					"service":       "container.googleapis.com",
					"serviceTitle":  "Kubernetes Engine API",
					"activationUrl": "https://console.developers.google.com/apis/api/container.googleapis.com/overview?project=billing-project-271011",
				},
			},
		},
	}

	fe := ParseGCPError(fmt.Errorf("wrapped: %w", gerr), "billing-project-271011")
	if !fe.IsWarn {
		t.Fatalf("expected SERVICE_DISABLED to be IsWarn=true")
	}
	if !strings.Contains(fe.Title, "Kubernetes Engine API") || !strings.Contains(fe.Title, "container.googleapis.com") {
		t.Fatalf("unexpected title: %q", fe.Title)
	}
	if fe.HintCmd != "gcloud services enable container.googleapis.com --project=billing-project-271011" {
		t.Fatalf("unexpected hint cmd: %q", fe.HintCmd)
	}
	if !strings.Contains(fe.URL, "container.googleapis.com") {
		t.Fatalf("expected activation URL, got %q", fe.URL)
	}

	block := RenderErrorBlock(gerr, "billing-project-271011", 80, 12, defaultTheme())
	if strings.Contains(block, `"@type"`) || strings.Contains(block, "Details:") {
		t.Fatalf("raw JSON leaked into rendered error block:\n%s", block)
	}
	if len(strings.Split(block, "\n")) > 12 {
		t.Fatalf("rendered error block exceeded maxRows=12")
	}
}

func TestParseGCPErrorPermissionDeniedStripsDetails(t *testing.T) {
	gerr := &googleapi.Error{
		Code:    403,
		Message: "Permission 'compute.instances.list' denied on resource",
		Details: []any{map[string]any{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": "IAM_PERMISSION_DENIED"}},
	}
	short := ShortGCPError(gerr, "demo-proj")
	if !strings.Contains(short, "Permission denied (403)") || strings.Contains(short, "ErrorInfo") {
		t.Fatalf("unexpected short error: %q", short)
	}
}
