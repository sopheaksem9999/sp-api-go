package query

import (
	"testing"
	"time"
)

// PostgreSQL timestamptz values keep the offset PHP's PDO prints; plain
// timestamps and other drivers keep the zone-less wire shape.
func TestNormaliseTimestamptzKeepsTheOffset(t *testing.T) {
	at := time.Date(2026, 12, 3, 10, 0, 0, 123000000, time.UTC)
	if got := normalise(at, "", "timestamptz"); got != "2026-12-03 10:00:00.123+00" {
		t.Fatalf("timestamptz = %v", got)
	}
	if got := normalise(at, "", "timestamp"); got != "2026-12-03 10:00:00.123" {
		t.Fatalf("timestamp = %v", got)
	}
	if got := normalise(at, "DATETIME", ""); got != "2026-12-03 10:00:00.123" {
		t.Fatalf("datetime = %v", got)
	}
	if got := normalise(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), "", "date"); got != "2026-12-03" {
		t.Fatalf("date = %v", got)
	}
	// A value read in another zone is rendered in UTC, as a UTC session would.
	zone := time.FixedZone("x", 7*3600)
	if got := normalise(time.Date(2026, 12, 3, 17, 0, 0, 0, zone), "", "timestamptz"); got != "2026-12-03 10:00:00+00" {
		t.Fatalf("offset value = %v", got)
	}
}
