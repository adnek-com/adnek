package semantic

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCompileApps(t *testing.T) {
	c := DefaultCatalog()
	day := func(q Query) Query { q.SiteIDs, q.From, q.To = []uint32{1}, "2026-01-01", "2026-01-01"; return q }

	// The exception groups list: event mode over exception rows.
	sql, _, err := c.Compile(7, day(Query{Metrics: []string{"exceptions", "crashes", "visitors"},
		Dimensions: []string{"exception_fingerprint", "exception_type"}}))
	if err != nil {
		t.Fatal(err)
	}
	want := "SELECT props['fingerprint'] AS d0, name AS d1, countIf(type = 'exception') AS m0, countIf(type = 'exception' AND props['fatal'] = '1') AS m1, " +
		"uniqIf(visitor_id, session_id != 0) AS m2 FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND type = 'exception' GROUP BY d0, d1 ORDER BY m0 DESC LIMIT 100"
	if sql != want {
		t.Errorf("groups:\n got %s\nwant %s", sql, want)
	}

	// Versions: visit-level, so the visits table serves them with the crash-free shares.
	sql, _, err = c.Compile(7, day(Query{Metrics: []string{"visits", "crash_free_visits", "crash_free_visitors", "installs", "updates"},
		Dimensions: []string{"app_version"}}))
	if err != nil {
		t.Fatal(err)
	}
	want = "SELECT d0, count() AS m0, round(100 * countIf(s_crashed = 0) / count(), 1) AS m1, " +
		"round(100 - 100 * uniqIf(s_visitor, s_crashed > 0) / uniq(s_visitor), 1) AS m2, sum(s_inst) AS m3, sum(s_upd) AS m4 FROM " +
		sessionsFrom("", "app_version") + " GROUP BY d0 ORDER BY m0 DESC LIMIT 100"
	if sql != want {
		t.Errorf("versions:\n got %s\nwant %s", sql, want)
	}

	// Exceptions and crashes are per action (errors that joined no visit count), so they keep event mode, where the
	// visit-based shares and visits count only rows of visits (session_id != 0).
	sql, _, err = c.Compile(7, day(Query{Metrics: []string{"crashes", "crash_free_visits", "crash_free_visitors", "visits"}}))
	if err != nil {
		t.Fatal(err)
	}
	want = "SELECT countIf(type = 'exception' AND props['fatal'] = '1') AS m0, " +
		"round(100 - 100 * uniqIf(session_id, type = 'exception' AND props['fatal'] = '1' AND session_id != 0) / uniqIf(session_id, session_id != 0), 1) AS m1, " +
		"round(100 - 100 * uniqIf(visitor_id, type = 'exception' AND props['fatal'] = '1' AND session_id != 0) / uniqIf(visitor_id, session_id != 0), 1) AS m2, " +
		"uniqIf(session_id, session_id != 0) AS m3 FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? ORDER BY m0 DESC LIMIT 100"
	if sql != want {
		t.Errorf("crashes:\n got %s\nwant %s", sql, want)
	}
	if _, _, err := c.Compile(7, day(Query{Metrics: []string{"exceptions", "bounce_rate"}})); err == nil {
		t.Error("exceptions combined with a visit-level metric")
	}

	// A positive exception filter on visit-level metrics keeps session mode on raw events, without the visitless rows;
	// the counters follow the match, the crash-free share does not.
	sql, args, err := c.Compile(7, day(Query{Metrics: []string{"visits", "crash_free_visits"}, Dimensions: []string{"platform"},
		Filters: []Filter{{Dimension: "exception_fingerprint", Op: "eq", Values: []string{"0123456789abcdef"}}}}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sql, "countIf(type = 'exception' AND (props['fingerprint'] = ?)) AS s_exc") ||
		!strings.Contains(sql, "countIf(type = 'exception' AND props['fatal'] = '1') AS s_crashed") || !strings.Contains(sql, "any(platform) AS d0") ||
		!strings.Contains(sql, "AND session_id != 0 GROUP BY session_id") {
		t.Errorf("group versions: %s", sql)
	}
	if n := strings.Count(sql, "?"); n != len(args) {
		t.Errorf("%d placeholders, %d args", n, len(args))
	}

	// Event mode (by page): the per-visit shares fall back to event rows of visits.
	sql, _, err = c.Compile(7, day(Query{Metrics: []string{"crash_free_visits"}, Dimensions: []string{"page"}}))
	if err != nil || !strings.Contains(sql, "round(100 - 100 * uniqIf(session_id, type = 'exception' AND props['fatal'] = '1' AND session_id != 0) / uniqIf(session_id, session_id != 0), 1) AS m0") {
		t.Errorf("event mode: %s %v", sql, err)
	}

}

func TestExceptionFingerprintFormat(t *testing.T) {
	var e Engine // no connection: a malformed fingerprint never reaches ClickHouse
	for _, fp := range []string{"", "0123", "0123456789ABCDEF", "0123456789abcdeg", "0123456789abcdef0"} {
		if _, err := e.Exception(context.Background(), 1, 1, fp); !errors.Is(err, ErrExceptionNotFound) {
			t.Errorf("%q: %v", fp, err)
		}
	}
}

// exception_visitors counts errors that joined no visit (with a forwarded IP and user agent they are real visitors),
// and its definition says so.
func TestExceptionVisitorsVisitless(t *testing.T) {
	m := DefaultCatalog().metricByID["exception_visitors"]
	if strings.Contains(m.expr, linked) {
		t.Errorf("expr %q leaves out visitless errors", m.expr)
	}
	if strings.Contains(m.Details, "not counted") || !strings.Contains(m.Details, "Errors that joined no visit count too") ||
		!strings.Contains(m.Details, "one visitor per day") {
		t.Errorf("details = %q", m.Details)
	}
}
