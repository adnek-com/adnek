package sites

import (
	"errors"
	"testing"
	"time"
)

func TestWidgetValidate(t *testing.T) {
	ok := []Widget{
		{ID: "a", Type: WidgetKPI, X: 0, Y: 0, W: 12, H: 2, Metrics: []string{"visitors", "visits"}},
		{ID: "b", Type: WidgetTimeseries, X: 4, Y: 2, W: 8, H: 4, Metrics: []string{"visitors"}},
		{ID: "c", Type: WidgetBreakdown, X: 0, Y: 6, W: 6, H: 6, Metrics: []string{"visitors"}, Dimension: "channel"},
		{ID: "d", Type: WidgetMap, X: 6, Y: 6, W: 6, H: 6, Metrics: []string{"visitors"}, Geo: "DE"},
		{ID: "e", Type: WidgetGoals, X: 0, Y: 0, W: 6, H: 4},
		{ID: "f", Type: WidgetRealtime, X: 0, Y: 0, W: 3, H: 2},
		{ID: "g", Type: WidgetText, X: 0, Y: 0, W: 4, H: 2, Text: "# Hi"},
	}
	for _, w := range ok {
		if err := w.Validate(); err != nil {
			t.Errorf("%s: %v", w.Type, err)
		}
	}
	w := Widget{ID: "x", Type: WidgetBreakdown, W: 6, H: 6, Metrics: []string{"visitors"}, Dimension: "page"}
	if err := w.Validate(); err != nil || w.Limit != 10 {
		t.Errorf("breakdown default limit = %d, %v", w.Limit, err)
	}
	ts := Widget{ID: "x", Type: WidgetTimeseries, W: 6, H: 4, Metrics: []string{"visitors"}}
	if err := ts.Validate(); err != nil || ts.Interval != "day" {
		t.Errorf("timeseries default interval = %q, %v", ts.Interval, err)
	}
	bad := []Widget{
		{ID: "bad id!", Type: WidgetRealtime, W: 1, H: 1},
		{ID: "a", Type: WidgetRealtime, X: 8, W: 5, H: 1}, // overflows 12 columns
		{ID: "a", Type: WidgetRealtime, W: 1, H: 13},      // too tall
		{ID: "a", Type: WidgetKPI, W: 1, H: 1},            // no metrics
		{ID: "a", Type: WidgetTimeseries, W: 1, H: 1, Metrics: []string{"a", "b"}},
		{ID: "a", Type: WidgetBreakdown, W: 1, H: 1, Metrics: []string{"a"}}, // no dimension
		{ID: "a", Type: WidgetBreakdown, W: 1, H: 1, Metrics: []string{"a"}, Dimension: "page", Limit: 51},
		{ID: "a", Type: WidgetMap, W: 1, H: 1, Metrics: []string{"a"}, Geo: "de"},
		{ID: "a", Type: WidgetTimeseries, W: 1, H: 1, Metrics: []string{"a"}, Interval: "minute"},
		{ID: "a", Type: "iframe", W: 1, H: 1},
	}
	for _, w := range bad {
		if err := w.Validate(); !errors.Is(err, ErrInvalidDashboard) {
			t.Errorf("%+v: err = %v, want ErrInvalidDashboard", w, err)
		}
	}
}

func TestDashboardValidate(t *testing.T) {
	d := Dashboard{Name: "  Weekly  ", Visibility: SegmentPrivate}
	if err := d.Validate(); err != nil || d.Name != "Weekly" || d.Widgets == nil {
		t.Fatalf("validate = %v, %+v", err, d)
	}
	d.Widgets = []Widget{{ID: "a", Type: WidgetRealtime, W: 1, H: 1}, {ID: "a", Type: WidgetRealtime, W: 1, H: 1}}
	if err := d.Validate(); !errors.Is(err, ErrInvalidDashboard) {
		t.Errorf("duplicate widget ids: %v", err)
	}
	if err := (&Dashboard{Name: "x", Visibility: "public"}).Validate(); err == nil {
		t.Error("visibility public accepted")
	}
}

func TestShareValidateOrigins(t *testing.T) {
	s := DashboardShare{Period: "30d", Compare: "previous", EmbedOrigins: []string{"https://Example.com/", "https://*.example.org", "http://localhost:3000"}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if s.EmbedOrigins[0] != "https://example.com" {
		t.Errorf("origin not normalised: %v", s.EmbedOrigins)
	}
	for _, o := range []string{"*", "https://a.com/path", "http://a.com", "https://a.com; script-src *", "javascript:alert(1)", "https://a.com 'self'", "https://*"} {
		s := DashboardShare{Period: "30d", Compare: "off", EmbedOrigins: []string{o}}
		if err := s.Validate(); err == nil {
			t.Errorf("origin %q accepted", o)
		}
	}
	if err := (&DashboardShare{Period: "custom", Compare: "off", From: "2026-02-01", To: "2026-01-01"}).Validate(); err == nil {
		t.Error("custom period with to < from accepted")
	}
	if err := (&DashboardShare{Period: "forever", Compare: "off"}).Validate(); err == nil {
		t.Error("unknown period accepted")
	}
}

func TestSharePeriod(t *testing.T) {
	today := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		period, compare string
		cur             Range
		prev            *Range
	}{
		{"30d", "previous", Range{"2026-02-08", "2026-03-09"}, &Range{"2026-01-09", "2026-02-07"}},
		{"7d", "off", Range{"2026-03-03", "2026-03-09"}, nil},
		{"today", "year", Range{"2026-03-10", "2026-03-10"}, &Range{"2025-03-10", "2025-03-10"}},
		{"month", "off", Range{"2026-03-01", "2026-03-10"}, nil},
		{"last-month", "off", Range{"2026-02-01", "2026-02-28"}, nil},
		{"12m", "off", Range{"2025-03-01", "2026-02-28"}, nil},
	}
	for _, c := range cases {
		cur, prev := SharePeriod(c.period, "", "", c.compare, today)
		if cur != c.cur || (prev == nil) != (c.prev == nil) || (prev != nil && *prev != *c.prev) {
			t.Errorf("%s/%s = %v %v, want %v %v", c.period, c.compare, cur, prev, c.cur, c.prev)
		}
	}
	cur, prev := SharePeriod("custom", "2028-02-29", "2028-02-29", "year", today)
	if cur.From != "2028-02-29" || prev.From != "2027-02-28" {
		t.Errorf("leap day: %v %v", cur, prev)
	}
}
