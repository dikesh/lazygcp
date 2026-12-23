package loadbalancing

import (
	"strings"
	"testing"

	computeapi "google.golang.org/api/compute/v1"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
)

func TestBackendServiceMapping(t *testing.T) {
	scope := auth.Scope{Project: "demo-proj"}
	bs := &computeapi.BackendService{
		Name:                "api-backend",
		LoadBalancingScheme: "EXTERNAL_MANAGED",
		Protocol:            "HTTPS",
		EnableCDN:           true,
		Iap:                 &computeapi.BackendServiceIAP{Enabled: true},
		SecurityPolicy:      "https://www.googleapis.com/compute/v1/projects/demo-proj/global/securityPolicies/edge-waf",
		Backends: []*computeapi.Backend{
			{Group: "https://www.googleapis.com/compute/v1/projects/demo-proj/regions/asia-south1/networkEndpointGroups/checkout-neg"},
		},
		HealthChecks: []string{"https://www.googleapis.com/compute/v1/projects/demo-proj/global/healthChecks/hc-https"},
	}

	it := backendServiceToItem(scope, bs)
	if it.Location != "global" || it.Columns[4] != "1" || it.Columns[5] != "CDN,IAP,ARMOR" {
		t.Fatalf("unexpected backend service mapping: loc=%q cols=%v", it.Location, it.Columns)
	}
	if !strings.Contains(resource.FormatCommand(it.GcloudCmd), "--global") {
		t.Fatalf("expected --global flag, got %v", it.GcloudCmd)
	}
	if !strings.Contains(it.LogFilter, `backend_service_name="api-backend"`) {
		t.Fatalf("unexpected LogFilter: %q", it.LogFilter)
	}

	regional := &computeapi.BackendService{
		Name:     "internal-api",
		Region:   "https://www.googleapis.com/compute/v1/projects/demo-proj/regions/asia-south1",
		Protocol: "HTTP",
	}
	rit := backendServiceToItem(scope, regional)
	if rit.Location != "asia-south1" || rit.StatusTone != resource.ToneWarn {
		t.Fatalf("expected regional empty backend service warning, got loc=%q tone=%v", rit.Location, rit.StatusTone)
	}
	if !strings.Contains(resource.FormatCommand(rit.GcloudCmd), "--region=asia-south1") {
		t.Fatalf("expected --region=asia-south1, got %v", rit.GcloudCmd)
	}
}
