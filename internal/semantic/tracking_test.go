package semantic

import (
	"errors"
	"strings"
	"testing"
)

func TestTrackingQueries(t *testing.T) {
	c := DefaultCatalog()
	q := func(metrics, dims []string, filters ...Filter) Query {
		return Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-31", Metrics: metrics, Dimensions: dims, Filters: filters}
	}
	for _, tc := range []struct {
		name  string
		q     Query
		want  []string // substrings of the SQL
		wantN int      // bound args
	}{
		{"search keywords read searches only", q([]string{"searches", "visits"}, []string{"search_keyword"}),
			[]string{"props['search'] AS d0", "uniqExactIf((session_id, props['search'])", "AND type IN ('pageview', 'search') AND props['search'] != ''"}, 4},
		{"no-result keywords", q([]string{"searches"}, []string{"search_no_result"}), []string{"props['search_count'] = '0'"}, 4},
		{"time on page per page", q([]string{"pageviews", "avg_time_on_page"}, []string{"page"}),
			[]string{"arraySum(maxMapIf([if(name = '', cityHash64(event_id), cityHash64(session_id, name))], [toUInt64(duration_ms)], type = 'page_engagement').2)"}, 4},
		{"vitals by page", q([]string{"lcp_p75", "inp_p75", "cls_p75"}, []string{"page"}),
			[]string{"quantileIf(0.75)(toFloat64OrZero(props['lcp'])", "round(quantileIf(0.75)(toFloat64OrZero(props['cls']), type = 'page_engagement' AND mapContains(props, 'cls')), 3)"}, 4},
		{"lcp rating", q([]string{"vitals_samples"}, []string{"lcp_rating"}),
			[]string{"multiIf(toFloat64OrZero(props['lcp']) <= 2500, 'good', toFloat64OrZero(props['lcp']) <= 4000, 'needs_improvement', 'poor') AS d0"}, 4},
		{"content", q([]string{"content_impressions", "content_interactions", "content_interaction_rate"}, []string{"content_name"}),
			[]string{"type IN ('content_impression', 'content_interaction')"}, 4},
		{"visit-scoped custom dimension groups visits", q([]string{"visits", "bounce_rate"}, []string{"visit_props.plan"}),
			[]string{"argMinIf(props['plan'], ts, props['plan'] != '') AS d0", "FROM events WHERE"}, 6},
		{"visit-scoped custom dimension as a filter", q([]string{"pageviews"}, nil, Filter{Dimension: "visit_props.plan", Op: "eq", Values: []string{"pro"}}),
			[]string{"session_id IN (SELECT session_id FROM events WHERE", "HAVING argMinIf(props['plan'], ts, props['plan'] != '') = ?"}, 20},
		{"users", q([]string{"users", "user_visits"}, nil), []string{"uniqIf(user_id, user_id != '' AND session_id != 0)", "uniqIf(session_id, user_id != '' AND session_id != 0)"}, 4},
		{"scroll depth per page: the deepest report of each pageview", q([]string{"avg_scroll_depth"}, []string{"page"}),
			[]string{"round(arrayAvg(maxMapIf([if(name = '', cityHash64(event_id), cityHash64(session_id, name))], [toFloat64OrZero(props['scroll'])], type = 'page_engagement' AND mapContains(props, 'scroll')).2))"}, 4},
		{"scroll depth buckets count visits", q([]string{"visits"}, []string{"scroll_depth"}),
			[]string{"multiIf(maxIf(toFloat64OrZero(props['scroll']), type = 'page_engagement' AND mapContains(props, 'scroll')) < 25, '0-24%'", "FROM events WHERE"}, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sql, args, err := c.Compile(9, tc.q)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range tc.want {
				if !strings.Contains(sql, w) {
					t.Errorf("sql lacks %q:\n%s", w, sql)
				}
			}
			if len(args) != tc.wantN || strings.Count(sql, "?") != len(args) {
				t.Errorf("%d args, %d placeholders, want %d", len(args), strings.Count(sql, "?"), tc.wantN)
			}
		})
	}

	for name, bad := range map[string]Query{
		"per-action metric in session mode": q([]string{"bounce_rate", "searches"}, nil),
		"bad visit prop key":                q([]string{"visits"}, []string{"visit_props.bad key"}),
		"key that would inject":             q([]string{"visits"}, []string{"visit_props.a']"}),
	} {
		if _, _, err := c.Compile(9, bad); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%s: err = %v, want ErrInvalidQuery", name, err)
		}
	}
	if !c.VisitorLevel(q([]string{"visits"}, []string{"user_id"})) {
		t.Error("user_id must be visitor-level")
	}
}

// TestSignedIn: the logged-in users shortcut selects whole visits with a user id, in event and session mode.
func TestSignedIn(t *testing.T) {
	c := DefaultCatalog()
	f := Filter{Dimension: "signed_in", Op: "eq", Values: []string{"yes"}}
	for _, m := range []string{"pageviews", "bounce_rate"} {
		sql, args, err := c.Compile(1, Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-31", Metrics: []string{m}, Filters: []Filter{f}})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(sql, "session_id IN (SELECT session_id FROM events WHERE") ||
			!strings.Contains(sql, "HAVING if(countIf(user_id != '') > 0, 'yes', 'no') = ?") || strings.Count(sql, "?") != len(args) {
			t.Errorf("%s: %s", m, sql)
		}
	}
	if c.VisitorLevel(Query{Filters: []Filter{f}}) {
		t.Error("signed_in is an aggregate dimension: no visits:read needed")
	}
}
