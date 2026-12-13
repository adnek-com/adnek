//go:build integration

package semantic_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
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

type fakeErrorStates []sites.ErrorGroupState

func (f fakeErrorStates) ErrorGroupStates(_ context.Context, orgID, siteID uint32) ([]sites.ErrorGroupState, error) {
	var out []sites.ErrorGroupState
	for _, s := range f {
		if s.OrgID == orgID && s.SiteID == siteID {
			out = append(out, s)
		}
	}
	return out, nil
}

// TestIntegrationErrorGroups lists a website's error groups with counts, releases and states (ignored groups only
// on request, resolved ones regressing per the release rule) and filters by state, source, release and env.
func TestIntegrationErrorGroups(t *testing.T) {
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

	const a, b, c, d, e = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb", "cccccccccccccccc", "dddddddddddddddd", "eeeeeeeeeeeeeeee"
	now := time.Now().UTC().Truncate(time.Second)
	daysAgo := func(n int) time.Time { return now.AddDate(0, 0, -n) }
	exc := func(fp string, at time.Time, session, visitor uint64, source, release, env string, fatal bool) event.Event {
		props := map[string]string{event.PropFingerprint: fp, event.PropMessage: "boom " + fp[:1], event.PropSource: source,
			event.PropRelease: release, event.PropEnv: env, event.PropFatal: "0"}
		if fatal {
			props[event.PropFatal] = "1"
		}
		if source == "server" {
			props[event.PropRoute] = "/users/:id"
		}
		return event.Event{OrgID: 1, SiteID: 1, Timestamp: at, EventID: uuid.New(), SessionID: session, VisitorID: visitor,
			Type: event.TypeException, Name: "TypeError", Path: "/", URL: "https://shop.example/", Props: props}
	}
	if err := db.WriteEvents(ctx, []event.Event{
		exc(a, daysAgo(20), 1, 1, "browser", "r1", "production", false), exc(a, daysAgo(20).Add(time.Minute), 1, 1, "browser", "r1", "production", false),
		exc(a, daysAgo(1), 0, 2, "browser", "r2", "production", true), // visitless, still counted
		exc(b, daysAgo(1), 3, 3, "server", "r2", "staging", false), exc(b, daysAgo(1).Add(time.Minute), 3, 3, "server", "r2", "staging", false),
		exc(b, daysAgo(1).Add(2*time.Minute), 4, 4, "server", "r2", "staging", false),
		exc(c, daysAgo(1), 5, 5, "browser", "r2", "production", false),
		exc(d, daysAgo(15), 6, 6, "browser", "r1", "production", false), exc(d, daysAgo(1), 6, 6, "browser", "r1", "production", false),
		exc(e, daysAgo(8), 7, 7, "browser", "r1", "production", false), exc(e, daysAgo(1), 7, 7, "browser", "r1", "production", false),
	}); err != nil {
		t.Fatal(err)
	}
	other := exc(a, daysAgo(1), 9, 9, "browser", "r2", "production", false) // another org's site: never read
	other.OrgID, other.SiteID = 2, 2
	if err := db.WriteEvents(ctx, []event.Event{other}); err != nil {
		t.Fatal(err)
	}
	until := now.Add(24 * time.Hour)
	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 10*time.Second)
	eng.UseErrorStates(fakeErrorStates{
		{OrgID: 1, SiteID: 1, Fingerprint: c, State: sites.ErrorIgnored, IgnoredUntil: &until},
		{OrgID: 1, SiteID: 1, Fingerprint: d, State: sites.ErrorResolved, ResolvedInRelease: "r2", UpdatedAt: daysAgo(10)}, // old r1 client: stays resolved
		{OrgID: 1, SiteID: 1, Fingerprint: e, State: sites.ErrorResolved, UpdatedAt: daysAgo(5)},                           // no release: any event regresses
	})
	list := func(q semantic.ErrorGroupQuery) []semantic.ErrorGroup {
		t.Helper()
		q.From, q.To = daysAgo(2), now.Add(time.Minute)
		gs, err := eng.ErrorGroups(ctx, 1, 1, q)
		if err != nil {
			t.Fatal(err)
		}
		return gs
	}
	fps := func(gs []semantic.ErrorGroup) []string {
		var out []string
		for _, g := range gs {
			out = append(out, g.Fingerprint+":"+g.State)
		}
		return out
	}
	all := list(semantic.ErrorGroupQuery{})
	if got, want := fps(all), []string{b + ":open", a + ":open", d + ":resolved", e + ":regressed"}; !slices.Equal(got, want) {
		t.Fatalf("default list = %v, want %v (ignored left out, most events first)", got, want)
	}
	ga, gb, ge := all[1], all[0], all[3]
	if ga.Events != 1 || ga.Unhandled != 1 || ga.Visitors != 1 || ga.Source != "browser" || ga.FirstRelease != "r1" || ga.LastRelease != "r2" ||
		!ga.FirstSeen.Equal(daysAgo(20)) || !ga.LastSeen.Equal(daysAgo(1)) || ga.Type != "TypeError" || ga.Message != "boom a" ||
		!ga.New || !ga.Returned.Equal(daysAgo(20).Add(time.Minute)) { // silent for 19 days before the period: new again
		t.Errorf("group a = %+v", ga)
	}
	if gb.Events != 3 || gb.Visitors != 2 || gb.Source != "server" || !gb.New || !gb.Returned.IsZero() || gb.Regressed {
		t.Errorf("group b = %+v", gb)
	}
	if !ge.Regressed || ge.New || ge.ResolvedInRelease != "" {
		t.Errorf("group e = %+v", ge)
	}
	for name, tc := range map[string]struct {
		q    semantic.ErrorGroupQuery
		want []string
	}{
		"ignored":   {semantic.ErrorGroupQuery{State: "ignored"}, []string{c + ":ignored"}},
		"regressed": {semantic.ErrorGroupQuery{State: "regressed"}, []string{e + ":regressed"}},
		"all":       {semantic.ErrorGroupQuery{State: "all", Limit: 2}, []string{b + ":open", a + ":open"}},
		"server":    {semantic.ErrorGroupQuery{Source: "server"}, []string{b + ":open"}},
		"release":   {semantic.ErrorGroupQuery{Release: "r1"}, []string{d + ":resolved", e + ":regressed"}},
		"env":       {semantic.ErrorGroupQuery{Env: "staging"}, []string{b + ":open"}},
	} {
		if got := fps(list(tc.q)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	if _, err := eng.ErrorGroups(ctx, 1, 1, semantic.ErrorGroupQuery{From: now, To: now, State: "x"}); err == nil {
		t.Error("an invalid query was run")
	}

	// The detail of one group carries its latest release, env and route and its state.
	g, err := eng.Exception(ctx, 1, 1, b)
	if err != nil {
		t.Fatal(err)
	}
	if g.Source != "server" || g.Release != "r2" || g.Env != "staging" || g.Route != "/users/:id" || g.Events != 3 || g.State != "open" {
		t.Errorf("exception b = %+v", g)
	}
	if g, err := eng.Exception(ctx, 1, 1, c); err != nil || g.State != "ignored" || g.IgnoredUntil == nil || !g.IgnoredUntil.Equal(until) {
		t.Errorf("exception c = %+v %v", g, err)
	}
	if g, err := eng.Exception(ctx, 1, 1, d); err != nil || g.State != "resolved" || g.ResolvedInRelease != "r2" || g.FirstRelease != "r1" {
		t.Errorf("exception d = %+v %v", g, err)
	}

	// Regressions are judged from the resolution on (site 3): exceptions of an older release after it, which stay
	// resolved, neither hide a later regressing exception nor turn a regressed group back to resolved.
	const f, h = "ffffffffffffffff", "1111111111111111"
	on3 := func(ev event.Event) event.Event { ev.SiteID = 3; return ev }
	if err := db.WriteEvents(ctx, []event.Event{
		on3(exc(f, daysAgo(20), 1, 1, "browser", "r2", "production", false)),
		on3(exc(f, daysAgo(15), 1, 1, "browser", "r1", "production", false)), // r1 raised it before the resolution
		on3(exc(f, daysAgo(5), 1, 1, "browser", "r1", "production", false)),  // old client after the resolution
		on3(exc(f, daysAgo(1), 1, 1, "browser", "r2", "production", false)),  // the resolving release again: regressed
		on3(exc(h, daysAgo(20), 2, 2, "browser", "r2", "production", false)),
		on3(exc(h, daysAgo(15), 2, 2, "browser", "r1", "production", false)),
		on3(exc(h, daysAgo(1), 2, 2, "browser", "r2", "production", false)),
		on3(exc(h, daysAgo(1).Add(time.Minute), 2, 2, "browser", "r1", "production", false)), // latest: an old client
	}); err != nil {
		t.Fatal(err)
	}
	eng3 := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 10*time.Second)
	eng3.UseErrorStates(fakeErrorStates{
		{OrgID: 1, SiteID: 3, Fingerprint: f, State: sites.ErrorResolved, ResolvedInRelease: "r2", UpdatedAt: daysAgo(10)},
		{OrgID: 1, SiteID: 3, Fingerprint: h, State: sites.ErrorResolved, ResolvedInRelease: "r2", UpdatedAt: daysAgo(10)},
	})
	gs, err := eng3.ErrorGroups(ctx, 1, 3, semantic.ErrorGroupQuery{From: daysAgo(2), To: now.Add(time.Minute), State: "all"})
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range gs {
		if g.State != sites.ErrorRegressed || !g.Regressed || g.New {
			t.Errorf("group %s: state %s regressed %v new %v, want a regression in the period", g.Fingerprint, g.State, g.Regressed, g.New)
		}
	}
	if len(gs) != 2 {
		t.Errorf("site 3: %d groups", len(gs))
	}
	// A period after the regressing exception: still regressed, but the regression is not new in it.
	if gs, err := eng3.ErrorGroups(ctx, 1, 3, semantic.ErrorGroupQuery{From: daysAgo(1).Add(30 * time.Second), To: now.Add(time.Minute), State: "all"}); err != nil ||
		len(gs) != 1 || gs[0].Fingerprint != h || gs[0].State != sites.ErrorRegressed || gs[0].Regressed {
		t.Errorf("after the regression: %+v %v", gs, err)
	}

	// An ignore until n more events expires by the fixed 90-day count (site 4), whatever period is listed: a long
	// period with older exceptions does not open it early, a past period does not keep it ignored after it expired.
	const early, late = "2222222222222222", "3333333333333333"
	on4 := func(ev event.Event) event.Event { ev.SiteID = 4; return ev }
	if err := db.WriteEvents(ctx, []event.Event{
		on4(exc(early, daysAgo(150), 1, 1, "browser", "r1", "production", false)),
		on4(exc(early, daysAgo(150).Add(time.Minute), 1, 1, "browser", "r1", "production", false)),
		on4(exc(early, daysAgo(10), 1, 1, "browser", "r1", "production", false)), // the one counted when it was ignored
		on4(exc(late, daysAgo(40), 2, 2, "browser", "r1", "production", false)),  // counted when it was ignored
		on4(exc(late, daysAgo(1), 2, 2, "browser", "r1", "production", false)),   // one more: the ignore expired
	}); err != nil {
		t.Fatal(err)
	}
	eng4 := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 10*time.Second)
	eng4.UseErrorStates(fakeErrorStates{
		{OrgID: 1, SiteID: 4, Fingerprint: early, State: sites.ErrorIgnored, IgnoreCount: 2, IgnoreBase: 1},
		{OrgID: 1, SiteID: 4, Fingerprint: late, State: sites.ErrorIgnored, IgnoreCount: 1, IgnoreBase: 1},
	})
	state := func(from, to time.Time, fp string) string {
		t.Helper()
		gs, err := eng4.ErrorGroups(ctx, 1, 4, semantic.ErrorGroupQuery{From: from, To: to, State: "all"})
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range gs {
			if g.Fingerprint == fp {
				return g.State
			}
		}
		return "missing"
	}
	if got := state(daysAgo(200), now.Add(time.Minute), early); got != sites.ErrorIgnored {
		t.Errorf("long period: %s, want ignored (1 exception in 90 days, open after 3)", got)
	}
	if got := state(daysAgo(45), daysAgo(30), late); got != sites.ErrorOpen {
		t.Errorf("past period: %s, want open (2 exceptions in 90 days, open after 2)", got)
	}
	if _, err := eng4.ErrorGroups(ctx, 1, 4, semantic.ErrorGroupQuery{From: daysAgo(4000), To: now}); !errors.Is(err, semantic.ErrInvalidQuery) {
		t.Errorf("a period over the range limit: %v", err)
	}

	// Report filters select the exceptions counted (site 5): events and visitors of matching ones only (a visitless
	// exception included), groups without one left out, first seen still the group's.
	on5 := func(ev event.Event, country, path string) event.Event {
		ev.SiteID, ev.Country, ev.Path = 5, country, path
		return ev
	}
	if err := db.WriteEvents(ctx, []event.Event{
		on5(exc(a, daysAgo(1), 1, 1, "browser", "r1", "production", false), "FR", "/"),
		on5(exc(a, daysAgo(1).Add(time.Minute), 2, 2, "browser", "r1", "production", false), "DE", "/"),
		on5(exc(a, daysAgo(1).Add(2*time.Minute), 2, 2, "browser", "r1", "production", false), "DE", "/"),
		on5(exc(a, daysAgo(1).Add(3*time.Minute), 0, 3, "server", "r1", "production", false), "DE", "/"), // visitless
		on5(exc(b, daysAgo(1), 4, 4, "browser", "r1", "production", false), "FR", "/checkout"),
	}); err != nil {
		t.Fatal(err)
	}
	filtered := func(fs ...semantic.Filter) []string {
		t.Helper()
		gs, err := eng.ErrorGroups(ctx, 1, 5, semantic.ErrorGroupQuery{From: daysAgo(2), To: now.Add(time.Minute), Filters: fs})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, g := range gs {
			out = append(out, fmt.Sprintf("%s:%d/%d", g.Fingerprint[:1], g.Events, g.Visitors))
			if g.Fingerprint == a && !g.FirstSeen.Equal(daysAgo(1)) {
				t.Errorf("filtered group a: first seen %v, want the group's first exception", g.FirstSeen)
			}
		}
		return out
	}
	for name, tc := range map[string]struct {
		fs   []semantic.Filter
		want []string
	}{
		"none":        {nil, []string{"a:4/3", "b:1/1"}},
		"country=DE":  {[]semantic.Filter{{Dimension: "country", Op: "eq", Values: []string{"DE"}}}, []string{"a:3/2"}},
		"country!=DE": {[]semantic.Filter{{Dimension: "country", Op: "neq", Values: []string{"DE"}}}, []string{"a:1/1", "b:1/1"}},
		"page":        {[]semantic.Filter{{Dimension: "page", Op: "eq", Values: []string{"/checkout"}}}, []string{"b:1/1"}},
		"source":      {[]semantic.Filter{{Dimension: "exception_source", Op: "eq", Values: []string{"server"}}}, []string{"a:1/1"}},
	} {
		if got := filtered(tc.fs...); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}
