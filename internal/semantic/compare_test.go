package semantic

import (
	"reflect"
	"testing"
)

// Interval results list every bucket of the period, so a comparison aligns bucket i with bucket i (the reviewer's
// case: no traffic on Nov 21 must not pair Nov 22 with the comparison's second day).
func TestFillBuckets(t *testing.T) {
	cat := DefaultCatalog()
	cols := []Column{{ID: "date", Kind: "time"}, {ID: "visits", Kind: "metric"}, {ID: "bounce_rate", Kind: "metric"}}
	for _, c := range []struct {
		name string
		q    Query
		rows [][]any
		want [][]any
	}{
		{"day", Query{From: "2026-11-20", To: "2026-11-22", Interval: "day"},
			[][]any{{"2026-11-20", uint64(1), 0.0}, {"2026-11-22", uint64(1), 100.0}},
			[][]any{{"2026-11-20", uint64(1), 0.0}, {"2026-11-21", uint64(0), nil}, {"2026-11-22", uint64(1), 100.0}}},
		{"day, newest first", Query{From: "2026-11-20", To: "2026-11-22", Interval: "day", Sort: []Sort{{Field: "date", Desc: true}}},
			[][]any{{"2026-11-21", uint64(2), 50.0}},
			[][]any{{"2026-11-22", uint64(0), nil}, {"2026-11-21", uint64(2), 50.0}, {"2026-11-20", uint64(0), nil}}},
		{"limit counts buckets", Query{From: "2026-11-20", To: "2026-11-22", Interval: "day", Limit: 2},
			[][]any{{"2026-11-22", uint64(1), 0.0}},
			[][]any{{"2026-11-20", uint64(0), nil}, {"2026-11-21", uint64(0), nil}}},
		{"week from a Wednesday", Query{From: "2026-11-18", To: "2026-12-01", Interval: "week"},
			[][]any{{"2026-11-30", uint64(3), 0.0}},
			[][]any{{"2026-11-16", uint64(0), nil}, {"2026-11-23", uint64(0), nil}, {"2026-11-30", uint64(3), 0.0}}},
		{"month", Query{From: "2026-11-15", To: "2027-01-10", Interval: "month"},
			[][]any{{"2026-12-01", uint64(3), 0.0}},
			[][]any{{"2026-11-01", uint64(0), nil}, {"2026-12-01", uint64(3), 0.0}, {"2027-01-01", uint64(0), nil}}},
		{"local days", Query{From: "2026-03-08", To: "2026-03-09", Interval: "day", Timezone: "America/New_York"},
			nil, [][]any{{"2026-03-08", uint64(0), nil}, {"2026-03-09", uint64(0), nil}}},
		{"a row outside the buckets keeps the result", Query{From: "2026-11-20", To: "2026-11-21", Interval: "day"},
			[][]any{{"2026-11-25", uint64(1), 0.0}}, [][]any{{"2026-11-25", uint64(1), 0.0}}},
		{"dimensions are not filled", Query{From: "2026-11-20", To: "2026-11-22", Interval: "day", Dimensions: []string{"country"}},
			[][]any{{"2026-11-20", uint64(1), 0.0}}, [][]any{{"2026-11-20", uint64(1), 0.0}}},
	} {
		res := &Result{Columns: cols, Rows: c.rows}
		cat.fillBuckets(res, c.q)
		if !reflect.DeepEqual(res.Rows, c.want) {
			t.Errorf("%s:\n got %v\nwant %v", c.name, res.Rows, c.want)
		}
	}

	// Hours of the 23-hour DST day in New York: 23 buckets with their local offsets.
	res := &Result{Columns: cols[:2]}
	cat.fillBuckets(res, Query{From: "2026-03-08", To: "2026-03-08", Interval: "hour", Timezone: "America/New_York"})
	if len(res.Rows) != 23 || res.Rows[0][0] != "2026-03-08T00:00:00-05:00" || res.Rows[2][0] != "2026-03-08T03:00:00-04:00" {
		t.Errorf("hours: %d rows, %v", len(res.Rows), res.Rows[:3])
	}
}
