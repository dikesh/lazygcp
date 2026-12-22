package auth

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadGcloudConfigs(t *testing.T) {
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "configurations")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "active_config"), []byte("prod\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prodINI := `[core]
account = dev@example.com
project = prod-payments-eu

[compute]
region = europe-west1
zone = europe-west1-b

[auth]
impersonate_service_account = deploy@prod-payments-eu.iam.gserviceaccount.com
`
	devINI := `[core]
account = dev@example.com
project = dev-sandbox
`
	if err := os.WriteFile(filepath.Join(cfgDir, "config_prod"), []byte(prodINI), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config_default"), []byte(devINI), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("CLOUDSDK_ACTIVE_CONFIG_NAME", "")
	configs, active := LoadGcloudConfigs(dir)
	if len(configs) != 2 {
		t.Fatalf("expected 2 configs, got %d", len(configs))
	}
	if !active.Active || active.Name != "prod" {
		t.Fatalf("expected active config 'prod', got %+v", active)
	}
	if active.Project != "prod-payments-eu" || active.Region != "europe-west1" || active.Zone != "europe-west1-b" {
		t.Fatalf("unexpected active fields: %+v", active)
	}
	if active.ImpersonateSA != "deploy@prod-payments-eu.iam.gserviceaccount.com" {
		t.Fatalf("unexpected impersonate SA: %q", active.ImpersonateSA)
	}
	// Active config sorts first.
	if configs[0].Name != "prod" {
		t.Fatalf("expected active config first, got %q", configs[0].Name)
	}
}

func TestIsProdProject(t *testing.T) {
	cases := []struct {
		project string
		want    bool
	}{
		{"prod-payments-eu", true},
		{"payments-prd-01", true},
		{"my_production_app", true},
		{"staging-payments-eu", false},
		{"dev-sandbox", false},
		{"reproduce-bug", false},
	}
	for _, tc := range cases {
		if got := IsProdProject(tc.project); got != tc.want {
			t.Errorf("IsProdProject(%q) = %v, want %v", tc.project, got, tc.want)
		}
	}
}
