package semantic

import (
	"errors"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/sites"
)

func TestCompileActive(t *testing.T) {
	c := DefaultCatalog()
	q := Query{SiteIDs: []uint32{1}, From: "2026-03-01", To: "2026-03-31", Timezone: "Europe/Berlin", Metrics: []string{"dau"}}
	sql, args, err := c.Compile(1, q)
	if err != nil {
		t.Fatal(err)
	}
	// DAU alone reads no day before the period; its series has exactly the period's 31 days (DST in between).
	if !strings.Contains(sql, "toDate(ts, 'Europe/Berlin')") || args[len(args)-3] != "2026-03-01" || args[len(args)-2] != 31 {
		t.Errorf("dau: %s %v", sql, args)
	}
	q.Metrics = []string{"stickiness"}
	if _, args, _ = c.Compile(1, q); args[len(args)-3] != "2026-01-31" || args[len(args)-2] != 60 {
		t.Errorf("stickiness reads 29 days before the period: %v", args)
	}

	for name, bad := range map[string]Query{
		"dimension":  {Metrics: []string{"dau"}, Dimensions: []string{"platform"}},
		"mixed":      {Metrics: []string{"dau", "visitors"}},
		"hour":       {Metrics: []string{"wau"}, Interval: "hour"},
		"visit dim":  {Metrics: []string{"mau"}, Filters: []Filter{{Dimension: "exit_page", Op: "eq", Values: []string{"/"}}}},
		"duplicated": {Metrics: []string{"dau", "dau"}},
	} {
		bad.SiteIDs, bad.From, bad.To = []uint32{1}, "2026-03-01", "2026-03-02"
		if _, _, err := c.Compile(1, bad); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%s: err = %v, want invalid", name, err)
		}
	}
	calc := sites.CalculatedMetric{ID: 1, Name: "x", MetricA: "dau", Op: "ratio", MetricB: "visitors", Format: "number"}
	if _, err := c.compile(1, Query{SiteIDs: []uint32{1}, From: "2026-03-01", To: "2026-03-02", Metrics: []string{"calc:1"}}, nil,
		[]sites.CalculatedMetric{calc}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("calculated metric over dau: err = %v, want invalid", err)
	}
}
