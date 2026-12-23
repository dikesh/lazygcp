package certmanager

import (
	"strings"
	"testing"

	cm "google.golang.org/api/certificatemanager/v1"

	"github.com/dikesh/lazygcp/internal/auth"
	"github.com/dikesh/lazygcp/internal/resource"
)

func TestCertificateMapAndEntryDrillDown(t *testing.T) {
	scope := auth.Scope{Project: "demo-proj"}
	mapName := "projects/demo-proj/locations/global/certificateMaps/prod-edge-map"
	m := &cm.CertificateMap{
		Name:       mapName,
		UpdateTime: "2026-12-22T12:30:00Z",
		GclbTargets: []*cm.GclbTarget{
			{
				TargetHttpsProxy: "//compute.googleapis.com/projects/demo-proj/global/targetHttpsProxies/prod-https-proxy",
				IpConfigs:        []*cm.IpConfig{{IpAddress: "34.111.22.33"}},
			},
		},
	}

	mit := certMapToItem(scope, m)
	if !mit.IsContainer || mit.NextPath != "maps/"+mapName {
		t.Fatalf("expected drillable cert map, got container=%v next=%q", mit.IsContainer, mit.NextPath)
	}
	if mit.Status != "ATTACHED" || mit.Columns[2] != "prod-https-proxy" {
		t.Fatalf("unexpected cert map status/targets: %q / %v", mit.Status, mit.Columns)
	}

	p := New(nil)
	if p.ParentPath(mit.NextPath) != PathMaps {
		t.Fatalf("expected ParentPath=%q, got %q", PathMaps, p.ParentPath(mit.NextPath))
	}
	if p.FormatPath(mit.NextPath) != "Certificate Maps / prod-edge-map" {
		t.Fatalf("unexpected FormatPath: %q", p.FormatPath(mit.NextPath))
	}

	entry := &cm.CertificateMapEntry{
		Name:         mapName + "/certificateMapEntries/api-entry",
		Hostname:     "api.example.com",
		Certificates: []string{"projects/demo-proj/locations/global/certificates/api-tls-cert"},
		State:        "ACTIVE",
		UpdateTime:   "2026-12-22T12:35:00Z",
	}
	eit := certMapEntryToItem(scope, mapName, entry)
	if eit.Name != "api-entry" || eit.Columns[1] != "api.example.com" || eit.Columns[2] != "api-tls-cert" || eit.StatusTone != resource.ToneOK {
		t.Fatalf("unexpected cert map entry item: %+v", eit)
	}
	if cmd := resource.FormatCommand(eit.GcloudCmd); !strings.Contains(cmd, "maps entries describe api-entry --map=prod-edge-map") {
		t.Fatalf("unexpected entry gcloud cmd: %q", cmd)
	}
}

func TestCertificateAndDNSAuthMapping(t *testing.T) {
	scope := auth.Scope{Project: "demo-proj"}
	cert := &cm.Certificate{
		Name:        "projects/demo-proj/locations/global/certificates/wildcard-tls",
		SanDnsnames: []string{"example.com", "*.example.com"},
		ExpireTime:  "2027-03-01T00:00:00Z",
		Managed: &cm.ManagedCertificate{
			State: "PROVISIONING",
			ProvisioningIssue: &cm.ProvisioningIssue{
				Reason:  "AUTHORIZATION_ISSUE",
				Details: "Waiting for CNAME propagation",
			},
		},
	}
	cit := certificateToItem(scope, cert)
	if cit.Columns[1] != "MANAGED" || cit.Status != "PROVISIONING" || cit.StatusTone != resource.ToneWarn {
		t.Fatalf("unexpected certificate mapping: cols=%v status=%q tone=%v", cit.Columns, cit.Status, cit.StatusTone)
	}
	if !strings.Contains(cit.Columns[2], "*.example.com") {
		t.Fatalf("expected wildcard domain in columns: %v", cit.Columns)
	}

	authz := &cm.DnsAuthorization{
		Name:   "projects/demo-proj/locations/global/dnsAuthorizations/example-auth",
		Domain: "example.com",
		Type:   "FIXED_RECORD",
		DnsResourceRecord: &cm.DnsResourceRecord{
			Name: "_acme-challenge.example.com.",
			Type: "CNAME",
			Data: "abc123.authorize.certificatemanager.goog.",
		},
	}
	ait := dnsAuthToItem(scope, authz)
	if ait.Columns[1] != "example.com" || ait.Columns[2] != "_acme-challenge.example.com." || ait.Columns[4] != "CNAME" {
		t.Fatalf("unexpected DNS auth mapping: %v", ait.Columns)
	}
}
