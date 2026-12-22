package storage

import "testing"

func TestParentPath(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"my-bucket/", ""},
		{"my-bucket/releases/", "my-bucket/"},
		{"my-bucket/releases/2026/", "my-bucket/releases/"},
	}
	for _, tc := range cases {
		if got := ParentPath(tc.in); got != tc.want {
			t.Errorf("ParentPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
