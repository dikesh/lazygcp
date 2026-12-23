package resource

import (
	"testing"
	"time"
)

func TestFormatTimestampLocalAndUTC(t *testing.T) {
	origLocal := time.Local
	origUTC := UseUTC()
	defer func() {
		time.Local = origLocal
		SetUseUTC(origUTC)
	}()

	time.Local = time.FixedZone("IST", 5*3600+30*60)

	SetUseUTC(false)
	if got := FormatTimestamp("2026-12-23T11:13:01Z"); got != "2026-12-23 16:43:01" {
		t.Fatalf("expected IST local time 2026-12-23 16:43:01, got %q", got)
	}
	if tz := TimezoneLabel(); tz != "IST" {
		t.Fatalf("expected TimezoneLabel IST, got %q", tz)
	}

	if !ToggleUTC() {
		t.Fatalf("expected ToggleUTC to switch to true")
	}
	if got := FormatTimestamp("2026-12-23T11:13:01Z"); got != "2026-12-23 11:13:01" {
		t.Fatalf("expected UTC time 2026-12-23 11:13:01, got %q", got)
	}
	if tz := TimezoneLabel(); tz != "UTC" {
		t.Fatalf("expected TimezoneLabel UTC, got %q", tz)
	}
}
