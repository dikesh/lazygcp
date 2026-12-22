package resource

import "testing"

func TestIsSensitiveKey(t *testing.T) {
	cases := []struct {
		key  string
		want bool
	}{
		{"env:STRIPE_API_KEY", true},
		{"env:DB_PASSWORD", true},
		{"env:AUTH_TOKEN", true},
		{"env:CLIENT_SECRET", true},
		{"env:NODE_ENV", false},
		{"env:API_BASE_URL", false},
		{"Internal IP", false},
	}
	for _, tc := range cases {
		if got := IsSensitiveKey(tc.key); got != tc.want {
			t.Errorf("IsSensitiveKey(%q) = %v, want %v", tc.key, got, tc.want)
		}
	}
}

func TestCollectCopyFieldsDeduplicatesAndFlagsSecrets(t *testing.T) {
	item := Item{
		ID:       "projects/p/locations/us/services/api",
		Name:     "api",
		Location: "us-central1",
		Summary: []Field{
			{Key: "URL", Value: "https://api.run.app"},
			{Key: "Empty", Value: "-"},
		},
		CopyFields: []Field{
			{Key: "URL", Value: "https://api.run.app"}, // duplicate
			{Key: "env:DB_HOST", Value: "10.0.0.5"},
			{Key: "env:DB_PASSWORD", Value: "hunter2"},
		},
		GcloudCmd: []string{"gcloud", "run", "services", "describe", "api"},
	}

	fields := CollectCopyFields(item)
	byKey := make(map[string]Field, len(fields))
	for _, f := range fields {
		if _, dup := byKey[f.Key]; dup {
			t.Fatalf("duplicate key %q in CollectCopyFields", f.Key)
		}
		byKey[f.Key] = f
	}
	if _, ok := byKey["Empty"]; ok {
		t.Fatalf("expected '-' summary field to be skipped")
	}
	if byKey["Name"].Value != "api" {
		t.Fatalf("expected Name=api, got %+v", byKey["Name"])
	}
	if byKey["env:DB_HOST"].Value != "10.0.0.5" || byKey["env:DB_HOST"].Sensitive {
		t.Fatalf("unexpected DB_HOST field: %+v", byKey["env:DB_HOST"])
	}
	if !byKey["env:DB_PASSWORD"].Sensitive || byKey["env:DB_PASSWORD"].Value != "hunter2" {
		t.Fatalf("expected DB_PASSWORD to be flagged Sensitive with raw value preserved: %+v", byKey["env:DB_PASSWORD"])
	}
}
