package tools

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestNormalizeTimestamp(t *testing.T) {
	cases := []struct {
		in   int64
		want int64
	}{
		{1_774_334_979, 1_774_334_979_000_000},             // seconds
		{1_774_334_979_167, 1_774_334_979_167_000},         // milliseconds
		{1_774_334_979_167_237, 1_774_334_979_167_237},     // microseconds
		{1_774_334_979_167_237_000, 1_774_334_979_167_237}, // nanoseconds
	}
	for _, c := range cases {
		got, err := normalizeTimestamp(c.in, "start_time")
		if err != nil {
			t.Fatalf("normalizeTimestamp(%d) error: %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("normalizeTimestamp(%d) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestNormalizeTimestampRejectsInvalid(t *testing.T) {
	// int64 max is 19 digits, so a >19-digit input cannot be represented here;
	// Python's rejection path is unreachable with Go's int64 parameters.
	for _, in := range []int64{0, -1} {
		if _, err := normalizeTimestamp(in, "start_time"); err == nil {
			t.Errorf("expected error for %d", in)
		}
	}
}

func TestNormalizeTimeRangeRejectsInverted(t *testing.T) {
	if _, _, err := normalizeTimeRange(2_000, 1_000); err == nil {
		t.Error("expected error for inverted range")
	}
}

func TestParseOrgIDs(t *testing.T) {
	got := parseOrgIDs(" default, network ,, system ")
	want := []string{"default", "network", "system"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("index %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

func TestNormalizeTimestampPlausibility(t *testing.T) {
	// 12-digit values are unambiguously milliseconds (year 2001-2033).
	got, err := normalizeTimestamp(999_999_999_999, "start_time")
	if err != nil || got != 999_999_999_999*1_000 {
		t.Errorf("12-digit ms = %d, %v", got, err)
	}
	// 11-digit microseconds range (14-16 digit band is a distinct, documented band).
	got, err = normalizeTimestamp(10_000_000_000_000, "start_time")
	if err != nil || got != 10_000_000_000_000 {
		t.Errorf("14-digit us = %d, %v", got, err)
	}
	// Second-scale values with an overflowing microsecond product are rejected,
	// not wrapped around. A 10-digit seconds value * 1e6 stays in range.
	if _, err := normalizeTimestamp(9_999_999_999, "start_time"); err != nil {
		t.Errorf("max 10-digit seconds should be valid: %v", err)
	}
}

func TestResolveTargetOrgsCap(t *testing.T) {
	ids := make([]string, maxAggregateOrgs+1)
	for i := range ids {
		ids[i] = fmt.Sprintf("org%02d", i)
	}
	if _, err := resolveTargetOrgs(context.Background(), nil, strings.Join(ids, ","), false); err == nil {
		t.Fatal("expected error when org_ids exceed cap")
	} else if !strings.Contains(err.Error(), "capped") {
		t.Fatalf("unexpected error: %v", err)
	}
}
