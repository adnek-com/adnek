package sites

import (
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPrivacyValidate(t *testing.T) {
	p := DefaultPrivacy()
	p.ExcludedIPs = []string{" 10.1.2.3/8 ", "203.0.113.7", "", "10.0.0.0/8", "::ffff:198.51.100.1", "2001:db8::1/32"}
	p.ExcludedUserAgents = []string{"Pingdom", "pingdom"}
	p.ExcludedQueryParams = []string{" Ref_ID ", "gclid"}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	want := DefaultPrivacy()
	want.ExcludedIPs = []string{"10.0.0.0/8", "203.0.113.7/32", "198.51.100.1/32", "2001:db8::/32"}
	want.ExcludedUserAgents = []string{"pingdom"}
	want.ExcludedQueryParams = []string{"ref_id", "gclid"}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("normalised = %+v\nwant %+v", p, want)
	}
	if !p.ExcludesIP(netip.MustParseAddr("10.200.0.1")) || p.ExcludesIP(netip.MustParseAddr("11.0.0.1")) ||
		!p.ExcludesIP(netip.MustParseAddr("::ffff:203.0.113.7")) {
		t.Error("ExcludesIP")
	}
	if !p.ExcludesUserAgent("Mozilla/5.0 PingdomBot") || p.ExcludesUserAgent("Mozilla/5.0") {
		t.Error("ExcludesUserAgent")
	}
	if !p.StripsParam("EMAIL") || !p.StripsParam("Ref_Id") || p.StripsParam("utm_source") {
		t.Error("StripsParam")
	}

	for name, bad := range map[string]Privacy{
		"retention":     {RetentionMonths: 12},
		"ip":            {ExcludedIPs: []string{"10.0.0.300"}},
		"too many ips":  {ExcludedIPs: list(101, "10.0.%d.%d")},
		"utm param":     {ExcludedQueryParams: []string{"utm_source"}},
		"mtm param":     {ExcludedQueryParams: []string{"MTM_campaign"}},
		"param with =":  {ExcludedQueryParams: []string{"a=b"}},
		"long ua":       {ExcludedUserAgents: []string{strings.Repeat("x", 201)}},
		"too many uas":  {ExcludedUserAgents: list(51, "agent%d-%d")},
		"neg retention": {RetentionMonths: -1},
	} {
		if err := bad.Validate(); !errors.Is(err, ErrInvalidPrivacy) {
			t.Errorf("%s: err = %v, want ErrInvalidPrivacy", name, err)
		}
	}
}

// list returns n distinct entries from a two-number format.
func list(n int, format string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf(format, i/250, i%250)
	}
	return out
}

func TestRetentionCutoff(t *testing.T) {
	now := time.Date(2026, 12, 10, 15, 4, 5, 0, time.UTC)
	if got := (Privacy{RetentionMonths: 25}).RetentionCutoff(now, nil); !got.Equal(time.Date(2024, 11, 10, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("25 months: %v", got)
	}
	if got := (Privacy{}).RetentionCutoff(now, nil); !got.IsZero() {
		t.Errorf("forever: %v", got)
	}
	// Month ends: the day is capped at the end of the target month, and the cutoff never moves backwards.
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 12, 0, 0, 0, time.UTC) }
	for _, c := range []struct {
		months int
		now    time.Time
		want   time.Time
	}{
		{1, day(2027, 3, 30), day(2027, 2, 28)},
		{1, day(2027, 3, 31), day(2027, 2, 28)},
		{1, day(2027, 4, 1), day(2027, 3, 1)},
		{1, day(2028, 3, 31), day(2028, 2, 29)},
		{6, day(2026, 8, 31), day(2026, 2, 28)},
		{12, day(2026, 12, 31), day(2025, 12, 31)},
	} {
		got := (Privacy{RetentionMonths: c.months}).RetentionCutoff(c.now, nil)
		if want := c.want.Truncate(24 * time.Hour); !got.Equal(want) {
			t.Errorf("%d months on %s: %s, want %s", c.months, c.now.Format(time.DateOnly), got, want)
		}
	}
	// A site's zone: midnight there, not UTC midnight (Los Angeles is UTC-7 in June).
	la, _ := time.LoadLocation("America/Los_Angeles")
	got := (Privacy{RetentionMonths: 1}).RetentionCutoff(time.Date(2026, 7, 15, 3, 0, 0, 0, time.UTC), la) // Jul 14 local
	if want := time.Date(2026, 6, 14, 7, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("Los Angeles: %s, want %s", got, want)
	}
}
