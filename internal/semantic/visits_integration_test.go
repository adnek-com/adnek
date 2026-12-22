//go:build integration

package semantic_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

type visitGoalList []sites.Goal

func (g visitGoalList) ListGoalsByOrg(context.Context, uint32) ([]sites.Goal, error) { return g, nil }

// TestIntegrationVisitLog runs the visits log, visit detail and profiles over hand-built visits: keyset paging,
// filters, goals, ecommerce, org/site scoping, cookieless vs consented profiles and the key binding.
func TestIntegrationVisitLog(t *testing.T) {
	ctx := t.Context()
	ctr, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:25.8-alpine",
		tcclickhouse.WithDatabase("adnek"), tcclickhouse.WithUsername("adnek"), tcclickhouse.WithPassword("adnek"))
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	url, err := ctr.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := clickhouse.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	db, err := clickhouse.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	// Relative to now: consented profiles are searched over the last 366 days.
	day := time.Now().UTC().Truncate(24 * time.Hour).Add(-48 * time.Hour)
	ymd := day.Format(time.DateOnly)
	type step struct {
		typ, path, name string
		value, revenue  float64
	}
	type visit struct {
		org, site uint32
		sid, vid  uint64
		consent   bool
		start     time.Time
		country   string
		steps     []step
	}
	pv := func(p string) step { return step{typ: event.TypePageview, path: p} }
	visits := []visit{
		{1, 1, 11, 100, false, day.Add(9 * time.Hour), "DE", []step{pv("/"), {typ: event.TypeEvent, path: "/", name: "signup", value: 5},
			pv("/pricing"), {typ: event.TypeOutlink, path: "/pricing", name: "https://github.com/adnek"}}},
		{1, 1, 12, 100, false, day.Add(11 * time.Hour), "DE", []step{pv("/docs"), {typ: event.TypeEngagement, path: "/docs"}, // passive: no actions
			{typ: event.TypeForm, path: "/docs", name: "contact"}}},
		{1, 1, 13, 200, true, day.Add(10 * time.Hour), "FR", []step{pv("/pricing"), {typ: event.TypeOrder, path: "/checkout", revenue: 129.5}}},
		{1, 1, 14, 200, true, day.Add(-30 * 24 * time.Hour), "FR", []step{pv("/old")}}, // consented id, a month earlier
		{1, 1, 15, 300, false, day.Add(-time.Hour), "DE", []step{pv("/yesterday")}},    // before the range
		{2, 1, 21, 100, false, day.Add(9 * time.Hour), "DE", []step{pv("/other-org")}},
		{1, 2, 31, 100, false, day.Add(9 * time.Hour), "DE", []step{pv("/other-site")}},
	}
	var events []event.Event
	for _, v := range visits {
		for i, s := range v.steps {
			e := event.Event{OrgID: v.org, SiteID: v.site, Timestamp: v.start.Add(time.Duration(i) * 42 * time.Second), EventID: uuid.New(),
				SessionID: v.sid, VisitorID: v.vid, Consent: v.consent, Type: s.typ, Path: s.path, Name: s.name, Value: s.value,
				Title: "T " + s.path, EntryPath: v.steps[0].path, Channel: "search", ReferrerHost: "google.com", Country: v.country,
				City: "Berlin", DeviceType: "desktop", Browser: "Firefox", OS: "Linux"}
			if s.revenue != 0 {
				e.Ecommerce = &event.Ecommerce{OrderID: "o-1", Revenue: s.revenue}
			}
			events = append(events, e)
		}
	}
	// Passive rows inside visit A (an error, an engagement report): no actions of their own.
	for i, typ := range []string{event.TypeException, "page_engagement"} {
		e := events[0]
		e.EventID, e.Type, e.Name, e.Timestamp = uuid.New(), typ, "", e.Timestamp.Add(time.Duration(10+i)*time.Second)
		events = append(events, e)
	}
	if err := db.WriteEvents(ctx, events); err != nil {
		t.Fatal(err)
	}

	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	value := 49.0
	eng.UseGoals(visitGoalList{{ID: 7, SiteID: 1, Name: "Signup", MatchType: sites.MatchEventName, MatchValue: "signup", Value: &value},
		{ID: 8, SiteID: 2, Name: "Other site", MatchType: sites.MatchPathEquals, MatchValue: "/"}}, time.Minute)
	vl, err := semantic.NewVisitLog(eng, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}

	list := func(q semantic.VisitsQuery) *semantic.VisitList {
		t.Helper()
		q.From, q.To = ymd, ymd
		res, err := vl.Visits(ctx, 1, 1, q)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	paths := func(vs []semantic.Visit) (out []string) {
		for _, v := range vs {
			out = append(out, v.EntryPage)
		}
		return out
	}

	// Keyset paging, newest first; other orgs, sites and days never appear.
	p1 := list(semantic.VisitsQuery{Limit: 2})
	if got := paths(p1.Visits); len(got) != 2 || got[0] != "/docs" || got[1] != "/pricing" || p1.NextCursor == "" {
		t.Fatalf("page 1 = %v cursor %q", got, p1.NextCursor)
	}
	p2 := list(semantic.VisitsQuery{Limit: 2, Cursor: p1.NextCursor})
	if got := paths(p2.Visits); len(got) != 1 || got[0] != "/" || p2.NextCursor != "" {
		t.Fatalf("page 2 = %v cursor %q", got, p2.NextCursor)
	}
	a := p2.Visits[0]
	if a.Actions != 4 || a.Pageviews != 2 || a.Events != 1 || a.Outlinks != 1 || a.ExitPage != "/pricing" || a.Duration != 126 ||
		a.Country != "DE" || a.Browser != "Firefox" || a.PersistentVisitor || len(a.Goals) != 1 || a.Goals[0].Name != "Signup" ||
		a.GoalRevenue == nil || *a.GoalRevenue != 49 {
		t.Errorf("visit A = %+v", a)
	}
	if b := p1.Visits[0]; b.Actions != 1 || b.Pageviews != 1 { // engagement and form events are no actions, as in visits
		t.Errorf("visit B = %+v", b)
	} else if bd, _, err := vl.Visit(ctx, 1, 1, b.ID); err != nil || len(bd.ActionList) != 1 {
		t.Errorf("visit B detail = %+v %v", bd, err)
	}
	c := p1.Visits[1]
	if !c.PersistentVisitor || c.Orders != 1 || c.OrderRevenue != 129.5 || len(c.Goals) != 0 || c.GoalRevenue != nil {
		t.Errorf("visit C = %+v", c)
	}

	// Filters select visits: a visit-level column, a pageview of a page, a negative event-level filter.
	for name, tc := range map[string]struct {
		f    []semantic.Filter
		want int
	}{
		"country":       {[]semantic.Filter{{Dimension: "country", Op: "eq", Values: []string{"FR"}}}, 1},
		"page":          {[]semantic.Filter{{Dimension: "page", Op: "eq", Values: []string{"/pricing"}}}, 2},
		"no signup":     {[]semantic.Filter{{Dimension: "event_name", Op: "neq", Values: []string{"signup"}}}, 2},
		"exit page":     {[]semantic.Filter{{Dimension: "exit_page", Op: "eq", Values: []string{"/docs"}}}, 1},
		"nothing":       {[]semantic.Filter{{Dimension: "country", Op: "eq", Values: []string{"US"}}}, 0},
		"other channel": {[]semantic.Filter{{Dimension: "channel", Op: "eq", Values: []string{"social"}}}, 0},
	} {
		if got := list(semantic.VisitsQuery{Filters: tc.f}); len(got.Visits) != tc.want {
			t.Errorf("%s: %d visits (%v), want %d", name, len(got.Visits), paths(got.Visits), tc.want)
		}
	}
	if _, err := vl.Visits(ctx, 1, 1, semantic.VisitsQuery{From: ymd, To: ymd, Cursor: "1.nope"}); !errors.Is(err, semantic.ErrInvalidQuery) {
		t.Errorf("bad cursor: %v", err)
	}

	// Visit detail: actions in order with offsets, durations, goal marks and order revenue.
	d, vid, err := vl.Visit(ctx, 1, 1, a.ID)
	if err != nil || vid != 100 || len(d.ActionList) != 5 || d.Actions != 4 {
		t.Fatalf("detail = %+v %d %v", d, vid, err)
	}
	if exc := d.ActionList[1]; exc.Type != event.TypeException || exc.Duration != nil || *d.ActionList[0].Duration != 42 {
		t.Errorf("the exception in the timeline: %+v", d.ActionList[:2])
	}
	ev := d.ActionList[2]
	if ev.Type != "event" || ev.Name != "signup" || ev.Value != 5 || ev.Offset != 42 || *ev.Duration != 42 || len(ev.Goals) != 1 ||
		d.ActionList[4].Name != "https://github.com/adnek" || d.ActionList[4].Duration != nil {
		t.Errorf("actions = %+v", d.ActionList)
	}
	if cd, _, err := vl.Visit(ctx, 1, 1, c.ID); err != nil || cd.ActionList[1].Revenue != 129.5 {
		t.Errorf("order action = %+v %v", cd, err)
	}
	// Keys are bound to their site and org.
	for name, call := range map[string]func() error{
		"other site": func() error { _, _, err := vl.Visit(ctx, 1, 2, a.ID); return err },
		"other org":  func() error { _, _, err := vl.Visit(ctx, 2, 1, a.ID); return err },
		"visitor as visit": func() error {
			_, _, err := vl.Visit(ctx, 1, 1, a.VisitorID)
			return err
		},
		"before WithSince": func() error { // MCP's max_range_days
			_, _, err := vl.Visit(semantic.WithSince(ctx, d.Start.AddDate(0, 0, 3)), 1, 1, a.ID)
			return err
		},
	} {
		if err := call(); !errors.Is(err, semantic.ErrVisitNotFound) {
			t.Errorf("%s: err = %v, want ErrVisitNotFound", name, err)
		}
	}

	// Profiles: a cookieless id covers its day; a consented id its lifetime (here a month).
	pa, vid, err := vl.Visitor(ctx, 1, 1, a.VisitorID)
	if err != nil || vid != 100 || pa.Persistent || pa.VisitCount != 2 || pa.Actions != 5 || len(pa.Goals) != 1 ||
		pa.Locations[0].Country != "DE" || !pa.FirstSeen.Equal(a.Start) {
		t.Errorf("cookieless profile = %+v %v", pa, err)
	}
	pc, _, err := vl.Visitor(ctx, 1, 1, c.VisitorID)
	if err != nil || !pc.Persistent || pc.VisitCount != 2 || pc.Visits[1].EntryPage != "/old" || pc.Orders != 1 {
		t.Errorf("consented profile = %+v %v", pc, err)
	}
	// Site ids are unique across orgs, so a key never meets another org in practice; if it did, the org scope
	// still keeps the other org's rows out.
	if po, _, err := vl.Visitor(ctx, 2, 1, a.VisitorID); err != nil || po.VisitCount != 1 || po.Visits[0].EntryPage != "/other-org" {
		t.Errorf("other org profile = %+v %v", po, err)
	}
}
