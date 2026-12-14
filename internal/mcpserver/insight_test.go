package mcpserver

import (
	"context"
	"encoding/json"
	"math"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// dayEngine answers daily series (100 a day, 500 on spike) and the insights queries of explain_change: visits 120 in
// the period (search 50, direct 70) against 100 before (search 20, direct 80).
type dayEngine struct{ spike string }

func (e dayEngine) Run(_ context.Context, _ semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	res := &semantic.Result{}
	switch {
	case q.Interval == "day":
		from, _ := time.Parse(time.DateOnly, q.From)
		to, _ := time.Parse(time.DateOnly, q.To)
		for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
			v := 100
			if d.Format(time.DateOnly) == e.spike {
				v = 500
			}
			res.Rows = append(res.Rows, []any{d.Format(time.DateOnly), v})
		}
	case len(q.Dimensions) == 0:
		res.Rows = [][]any{{map[bool]int{true: 120, false: 100}[q.From == "2026-03-08"]}}
	case q.Dimensions[0] == "channel" && q.From == "2026-03-08":
		res.Rows = [][]any{{"search", 50}, {"direct", 70}}
	case q.Dimensions[0] == "channel":
		res.Rows = [][]any{{"search", 20}, {"direct", 80}}
	}
	return res, nil
}

func insightClient(t *testing.T, o Options) *mcp.ClientSession {
	t.Helper()
	o.Sites = fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "UTC", VisitorLogEnabled: true}}, 2: {{ID: 2, OrgID: 2}}}
	o.Auth, o.Version = testAuth, "test"
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	return connect(t, srv.URL, "org1")
}

func decode[T any](t *testing.T, text string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return v
}

// TestAnomalies: the spike day is flagged above its weekday baseline; steady days are not; foreign sites fail.
func TestAnomalies(t *testing.T) {
	cs := insightClient(t, Options{Engine: dayEngine{spike: "2026-03-10"}})
	res, text := call(t, cs, "get_anomalies", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-14"})
	out := decode[AnomaliesOutput](t, text)
	if res.IsError || len(out.Anomalies) != 1 || out.Anomalies[0].Date != "2026-03-10" || out.Anomalies[0].Direction != "above" ||
		out.Anomalies[0].Typical != 100 || out.Judged != 14 {
		t.Errorf("get_anomalies: %s", text)
	}
	if res, text := call(t, cs, "get_anomalies", map[string]any{"site_id": 2}); !res.IsError {
		t.Errorf("foreign site: %s", text)
	}
}

// TestForecast: a flat series forecasts itself with a zero-width interval; the model recovers trend and weekday effect.
func TestForecast(t *testing.T) {
	cs := insightClient(t, Options{Engine: dayEngine{}})
	res, text := call(t, cs, "get_forecast", map[string]any{"site_id": 1, "to": "2026-03-31", "horizon": 7})
	out := decode[ForecastOutput](t, text)
	if res.IsError || len(out.Points) != 7 || out.Points[0].Date != "2026-04-01" || math.Abs(out.Points[0].Value-100) > 1e-6 ||
		out.Total == nil || math.Abs(*out.Total-700) > 1e-6 {
		t.Errorf("get_forecast: %s", text)
	}
	y := make([]float64, 56) // 10 + 2/day, +30 on the series' third weekday
	for i := range y {
		y[i] = 10 + 2*float64(i)
		if i%7 == 2 {
			y[i] += 30
		}
	}
	f := fitTrendWeekday(y, 0)
	if math.Abs(f.at(56)-122) > 0.5 || f.sd > 1 || math.Abs(f.at(58)-156) > 0.5 {
		t.Errorf("fit: %+v at56=%v at58=%v", f, f.at(56), f.at(58))
	}
}

// TestExplainChange: the total rose by 20; search (+30) drives it, direct (-10) offsets it.
func TestExplainChange(t *testing.T) {
	cs := insightClient(t, Options{Engine: dayEngine{}})
	res, text := call(t, cs, "explain_change", map[string]any{"site_id": 1, "from": "2026-03-08", "to": "2026-03-14",
		"metric": "visits", "dimensions": []string{"channel"}, "min_volume": 1})
	out := decode[ExplainOutput](t, text)
	if res.IsError || out.Direction != "up" || out.Change != 20 || len(out.Drivers) != 1 || out.Drivers[0].Value != "search" ||
		*out.Drivers[0].Contribution != 150 || len(out.Offsetting) != 1 || out.Offsetting[0].Value != "direct" ||
		out.Dimensions[0].Top != "search" || out.CompareFrom != "2026-03-01" {
		t.Errorf("explain_change: %s", text)
	}
}

// TestTimeseries: points carry the previous period's bucket at the same position.
func TestTimeseries(t *testing.T) {
	eng := &compareEngine{}
	cs := insightClient(t, Options{Engine: eng})
	res, text := call(t, cs, "get_timeseries", map[string]any{"site_id": 1, "metrics": []string{"visits"}, "from": "2026-03-08", "to": "2026-03-09"})
	out := decode[TimeseriesOutput](t, text)
	if res.IsError || eng.q.CompareFrom != "2026-03-06" || eng.q.CompareTo != "2026-03-07" || len(out.Points) != 2 ||
		out.Points[1].Values["visits"] != 7 || out.Points[1].Previous["visits"] != 5 {
		t.Errorf("get_timeseries: %s %+v", text, eng.q)
	}
}

type compareEngine struct{ q semantic.Query }

func (e *compareEngine) Run(_ context.Context, _ semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	e.q = q
	return &semantic.Result{Rows: [][]any{{"2026-03-08", 6}, {"2026-03-09", 7}},
		Comparison: &semantic.Comparison{From: q.CompareFrom, To: q.CompareTo, Rows: [][]any{{"2026-03-06", 4}, {"2026-03-07", 5}}}}, nil
}

// suggestEngine: confirmation and plain pages, a conversion-like and a plain event, a mailto link.
type suggestEngine struct{}

func (suggestEngine) Run(_ context.Context, _ semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	switch {
	case len(q.Dimensions) == 0:
		return &semantic.Result{Rows: [][]any{{1000}}}, nil
	case q.Dimensions[0] == "page":
		return &semantic.Result{Rows: [][]any{{"/", 900}, {"/thank-you", 40}, {"/welcome", 10}}}, nil
	}
	return &semantic.Result{Rows: [][]any{{"scroll", 300, 400, 0}, {"signup", 30, 30, 0}, {"mailto:hi@example.com", 5, 0, 5}}}, nil
}

type goalList []sites.Goal

func (g goalList) ListGoalsBySite(context.Context, uint32, uint32) ([]sites.Goal, error) {
	return g, nil
}

// TestSuggestGoals: conversion-like events come first, existing goals are left out, links carry no goal.
func TestSuggestGoals(t *testing.T) {
	cs := insightClient(t, Options{Engine: suggestEngine{}, Goals: goalList{{MatchType: sites.MatchPathEquals, MatchValue: "/welcome"}}})
	res, text := call(t, cs, "suggest_goals", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-31"})
	out := decode[SuggestGoalsOutput](t, text)
	var got []string
	for _, s := range out.Suggestions {
		got = append(got, s.Source+":"+s.Value+":"+map[bool]string{true: "goal", false: "-"}[s.Goal != nil])
	}
	want := "confirmation_page:/thank-you:goal contact_link:mailto:hi@example.com:- custom_event:signup:goal custom_event:scroll:goal"
	if res.IsError || strings.Join(got, " ") != want || out.Suggestions[0].Share != 4 {
		t.Errorf("suggest_goals = %s\n%s", strings.Join(got, " "), text)
	}
}

type fakeNotify struct{}

func (fakeNotify) ListAlerts(context.Context, uint32, uint32) ([]notify.Alert, error) {
	return []notify.Alert{{ID: 1, SiteID: 1, Name: "Traffic", AlertRule: notify.AlertRule{Metric: "visits", Condition: notify.Unusual},
		Channels: notify.Targets{MemberIDs: []int64{7}}, State: "firing"}}, nil
}

func (fakeNotify) ListReports(context.Context, uint32) ([]notify.Report, error) {
	return []notify.Report{
		{ID: 1, OrgID: 1, ReportFields: notify.ReportFields{Name: "Weekly", SiteIDs: []uint32{1}, MemberIDs: []int64{7}}},
		{ID: 2, OrgID: 1, ReportFields: notify.ReportFields{Name: "Foreign site", SiteIDs: []uint32{1, 2}}},
	}, nil
}

// TestNotifyReads: alerts and scheduled reports come without recipients; a report with a site the caller cannot read
// is hidden, as in REST.
func TestNotifyReads(t *testing.T) {
	cs := insightClient(t, Options{Engine: &fakeEngine{}, Notify: fakeNotify{}})
	if res, text := call(t, cs, "list_alerts", map[string]any{"site_id": 1}); res.IsError || !strings.Contains(text, `"state":"firing"`) ||
		strings.Contains(text, "member") || strings.Contains(text, "channels") {
		t.Errorf("list_alerts: %s", text)
	}
	if res, text := call(t, cs, "list_scheduled_reports", map[string]any{}); res.IsError || !strings.Contains(text, "Weekly") ||
		strings.Contains(text, "Foreign") || strings.Contains(text, "member") {
		t.Errorf("list_scheduled_reports: %s", text)
	}
}

type fakeVisits struct{}

func (fakeVisits) Visits(context.Context, uint32, uint32, semantic.VisitsQuery) (*semantic.VisitList, error) {
	return &semantic.VisitList{Visits: []semantic.Visit{{ID: "v1", EntryPage: "/a\u202e"}}}, nil
}

func (fakeVisits) Visit(context.Context, uint32, uint32, string) (*semantic.VisitDetail, uint64, error) {
	return &semantic.VisitDetail{Visit: semantic.Visit{ID: "v1"}, ActionList: []semantic.VisitAction{{Path: "/b", Title: "x\u200b"}}}, 42, nil
}

func (fakeVisits) Visitor(context.Context, uint32, uint32, string) (*semantic.VisitorProfile, uint64, error) {
	return &semantic.VisitorProfile{VisitorID: "p1", ProfileSummary: semantic.ProfileSummary{VisitCount: 1, Visits: []semantic.Visit{{ID: "v1"}}}}, 42, nil
}

func (fakeVisits) User(context.Context, uint32, uint32, string) (*semantic.UserProfile, error) {
	return &semantic.UserProfile{UserID: "u1"}, nil
}

// TestVisitsTools: the visits log needs visits:read and the site's visitor log, cleans visitor text and audits each call.
func TestVisitsTools(t *testing.T) {
	sink := &auditSink{}
	s := fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "UTC", VisitorLogEnabled: true}, {ID: 3, OrgID: 1, Timezone: "UTC"}}}
	srv := httptest.NewServer(Handler(Options{Sites: s, Engine: &fakeEngine{}, Auth: testAuth, Visits: fakeVisits{}, Audit: &audit.Writer{Store: sink}}))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "visits")
	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"list_visits", map[string]any{"site_id": 1}, `"entry_page":"/a"`},
		{"get_visit", map[string]any{"site_id": 1, "visit_id": "v1"}, `"title":"x"`},
		{"get_visitor_profile", map[string]any{"site_id": 1, "visitor_id": "p1"}, `"visitor_id":"p1"`},
		{"get_visitor_profile", map[string]any{"site_id": 1, "user_id": "u1"}, `"user_id":"u1"`},
	} {
		if res, text := call(t, cs, c.tool, c.args); res.IsError || !strings.Contains(text, c.want) {
			t.Errorf("%s: %s", c.tool, text)
		}
	}
	if ev := sink.take(); len(ev) != 4 || ev[0].Action != "visits.read" || ev[3].TargetType != "user" {
		t.Errorf("audit = %+v", ev)
	}
	if res, _ := call(t, cs, "list_visits", map[string]any{"site_id": 3}); !res.IsError {
		t.Error("visitor log off: allowed")
	}
	if res, _ := call(t, connect(t, srv.URL, "org1"), "list_visits", map[string]any{"site_id": 1}); !res.IsError {
		t.Error("without visits:read: allowed")
	}
	if res, _ := call(t, cs, "get_visitor_profile", map[string]any{"site_id": 1}); !res.IsError {
		t.Error("no id: allowed")
	}
}
