package semantic

import (
	"errors"
	"strings"
	"testing"
)

func TestCompileVisitDimensions(t *testing.T) {
	cat := DefaultCatalog()
	base := Query{SiteIDs: []uint32{1, 2}, From: "2026-01-01", To: "2026-01-07", Timezone: "Europe/Berlin", Metrics: []string{"visits"}}
	tests := []struct {
		name     string
		mut      func(*Query)
		contains []string
		sessions bool
	}{
		{"heatmap", func(q *Query) { q.Dimensions = []string{"visit_weekday", "visit_hour"} },
			[]string{"dateName('weekday', s_start, 'Europe/Berlin') AS v0", "formatDateTime(s_start, '%H', 'Europe/Berlin') AS v1",
				"count() AS m0", "GROUP BY v0, v1", "0 AS d0"}, true},
		{"after a regular dimension", func(q *Query) { q.Dimensions = []string{"channel", "engagement"} },
			[]string{"if(channel = 'website', 'other_websites', channel) AS d0", "if(s_actions > 1, 'engaged', 'bounced') AS v1", "GROUP BY d0, v1"}, true},
		{"filter in the outer query", func(q *Query) {
			q.Filters = []Filter{{Dimension: "visit_duration", Op: "in", Values: []string{"0-10 s", "10-30 s"}}}
		}, []string{") WHERE multiIf(s_dur < 10, '0-10 s'"}, true},
		{"visit number joins history", func(q *Query) { q.Dimensions = []string{"visitor_type"} },
			[]string{"arrayCount(x -> x < s_start, h_starts) + 1 AS s_visitno", "LEFT JOIN (SELECT visitor_id AS h_visitor",
				"if(s_visitno = 1, 'new', 'returning') AS v0"}, true},
		{"event-level filter keeps the raw path", func(q *Query) {
			q.Dimensions = []string{"visit_hour"}
			q.Filters = []Filter{{Dimension: "page", Op: "eq", Values: []string{"/"}}}
		}, []string{"FROM events WHERE", "formatDateTime(s_start, '%H', 'Europe/Berlin') AS v0"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := base
			tt.mut(&q)
			sql, args, err := cat.Compile(7, q)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range tt.contains {
				if !strings.Contains(sql, c) {
					t.Errorf("missing %q in %s", c, sql)
				}
			}
			if got := strings.Contains(sql, "FROM visits FINAL"); got != tt.sessions {
				t.Errorf("sessions table = %v, want %v", got, tt.sessions)
			}
			if n := strings.Count(sql, "?"); n != len(args) {
				t.Errorf("%d placeholders, %d args: %s %v", n, len(args), sql, args)
			}
		})
	}

	// Raw-only reads the history from events too.
	q := base
	q.Dimensions = []string{"visit_number"}
	sql, args, err := cat.RawOnly().Compile(7, q)
	if err != nil || strings.Contains(sql, "FROM visits") || strings.Count(sql, "?") != len(args) {
		t.Errorf("raw visit number: %v %s", err, sql)
	}

	// Event-level dimensions cannot be combined with visit dimensions.
	q = base
	q.Dimensions = []string{"page", "visit_hour"}
	if _, _, err := cat.Compile(7, q); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("page × visit_hour: %v, want invalid", err)
	}
}

func TestEngagementValues(t *testing.T) {
	for _, d := range engagementDimensions() {
		if len(d.Values) == 0 || d.visit == "" {
			t.Errorf("%s: no values or expression", d.ID)
		}
		for _, v := range d.Values { // every listed bucket label must appear in the expression (no typos)
			if d.ID != "visit_hour" && d.ID != "visit_weekday" && d.ID != "visit_actions" && d.ID != "visit_number" &&
				!strings.Contains(d.visit, "'"+v+"'") {
				t.Errorf("%s: value %q not produced by %s", d.ID, v, d.visit)
			}
		}
	}
}
