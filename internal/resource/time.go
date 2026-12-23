package resource

import (
	"strings"
	"sync/atomic"
	"time"
)

var useUTC atomic.Bool

// UseUTC reports whether timestamps are formatted in UTC instead of local time.
func UseUTC() bool { return useUTC.Load() }

// SetUseUTC sets global timestamp display mode (false = local timezone, true = UTC).
func SetUseUTC(utc bool) { useUTC.Store(utc) }

// ToggleUTC flips between local timezone and UTC and returns the new UTC state.
func ToggleUTC() bool {
	for {
		cur := useUTC.Load()
		next := !cur
		if useUTC.CompareAndSwap(cur, next) {
			return next
		}
	}
}

// DisplayLocation returns the active *time.Location for UI timestamp rendering and input parsing.
func DisplayLocation() *time.Location {
	if useUTC.Load() {
		return time.UTC
	}
	return time.Local
}

// TimezoneLabel returns the short label for the active display timezone (e.g. "IST", "EST", "UTC").
func TimezoneLabel() string {
	if useUTC.Load() {
		return "UTC"
	}
	tz, _ := time.Now().In(time.Local).Zone()
	if tz == "" {
		return "LOCAL"
	}
	return tz
}

// FormatTimestamp parses an RFC3339/RFC3339Nano timestamp and formats it in the active display timezone.
func FormatTimestamp(ts string) string {
	ts = strings.TrimSpace(ts)
	if ts == "" {
		return "-"
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, ts); err == nil {
			return t.In(DisplayLocation()).Format("2006-01-02 15:04:05")
		}
	}
	ts = strings.Replace(ts, "T", " ", 1)
	if len(ts) > 19 {
		return ts[:19]
	}
	return ts
}
