//go:build integration

package semantic_test

import (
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

// TestIntegrationExperiments stores visits that carry exp_checkout on their pageviews (control 5 % and b 15 % signup
// conversion, 200 visits each), a small exp_banner experiment sent on a custom event, visits without a variant and
// another org's visits with the same property, and checks the report: discovery, variants per visit (first value),
// conversions of the goal, uplift and significance, the minimum-sample status, filters and org scoping.
func TestIntegrationExperiments(t *testing.T) {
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

	day := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	var events []event.Event
	session := uint64(0)
	visit := func(org uint32, at time.Time, country string, props map[string]string, convert bool, eventProps map[string]string) {
		session++
		base := event.Event{OrgID: org, SiteID: 1, SessionID: session, VisitorID: session, Country: country, EntryPath: "/"}
		pv := base
		pv.EventID, pv.Timestamp, pv.Type, pv.Path, pv.Props = uuid.New(), at, event.TypePageview, "/", props
		events = append(events, pv)
		if convert {
			c := base
			c.EventID, c.Timestamp, c.Type, c.Path = uuid.New(), at.Add(time.Minute), event.TypePageview, "/signup"
			if props != nil {
				c.Props = map[string]string{"exp_checkout": "other"} // a later value never moves the visit
			}
			events = append(events, c)
		}
		if eventProps != nil {
			e := base
			e.EventID, e.Timestamp, e.Type, e.Name, e.Props = uuid.New(), at.Add(2*time.Minute), event.TypeEvent, "banner_seen", eventProps
			events = append(events, e)
		}
	}
	for i := range 200 {
		at := day.Add(time.Duration(i) * time.Minute)
		country := "DE"
		if i%2 == 1 {
			country = "FR"
		}
		visit(1, at, country, map[string]string{"exp_checkout": "control"}, i%20 == 0, nil) // 10 conversions
		visit(1, at, country, map[string]string{"exp_checkout": "b"}, i%20 < 3, nil)        // 30 conversions
	}
	for i := range 12 {
		visit(1, day.Add(time.Duration(i)*time.Hour), "DE", nil, i < 2, map[string]string{"exp_banner": []string{"a", "control"}[i%2]})
	}
	visit(1, day, "DE", nil, true, nil)                                          // no variant
	visit(2, day, "DE", map[string]string{"exp_checkout": "control"}, true, nil) // another org
	if err := db.WriteEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	goals := goalList{{ID: 5, SiteID: 1, MatchType: sites.MatchPathEquals, MatchValue: "/signup"}}
	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	eng.UseGoals(&goals, time.Minute)
	scope := semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}
	q := semantic.ExperimentsQuery{From: "2026-11-10", To: "2026-11-11", Timezone: "UTC", GoalID: 5}

	res, err := eng.Experiments(ctx, scope, q)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Experiments) != 2 || res.Experiments[0].Property != "exp_checkout" || res.Experiments[1].Name != "banner" {
		t.Fatalf("experiments = %+v, want exp_checkout then banner (most used first)", res.Experiments)
	}
	co := res.Experiments[0]
	if co.Visits != 400 || len(co.Variants) != 2 {
		t.Fatalf("checkout = %+v", co)
	}
	c, b := co.Variants[0], co.Variants[1]
	if c.Variant != "control" || !c.Control || c.Visits != 200 || c.Visitors != 200 || c.Conversions != 10 || c.ConversionRate != 0.05 {
		t.Errorf("control = %+v", c)
	}
	if b.Variant != "b" || b.Conversions != 30 || b.ConversionRate != 0.15 || b.Uplift == nil || *b.Uplift != 2 ||
		b.Status != semantic.VariantSignificant || b.PValue == nil || *b.PValue >= 0.001 {
		t.Errorf("b = %+v", b)
	}
	banner := res.Experiments[1]
	if banner.Visits != 12 || banner.Variants[0].Variant != "control" || banner.Variants[1].Status != semantic.VariantInsufficient {
		t.Errorf("banner = %+v", banner)
	}

	// One experiment by name, filtered to German visits: half of each variant.
	q.Experiment, q.Filters = "checkout", []semantic.Filter{{Dimension: "country", Op: "eq", Values: []string{"DE"}}}
	res, err = eng.Experiments(ctx, scope, q)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Experiments) != 1 || res.Experiments[0].Visits != 200 || res.Experiments[0].Variants[0].Conversions != 10 {
		t.Errorf("filtered = %+v", res.Experiments)
	}

	// Another org sees only its own visit; an unknown goal and a bad name are invalid queries.
	res, err = eng.Experiments(ctx, semantic.Scope{OrgID: 2, SiteIDs: []uint32{1}}, semantic.ExperimentsQuery{From: q.From, To: q.To, GoalID: 5})
	if err != nil || len(res.Experiments) != 1 || res.Experiments[0].Visits != 1 {
		t.Errorf("org 2 = %+v, %v", res, err)
	}
	for _, bad := range []semantic.ExperimentsQuery{{From: q.From, To: q.To, GoalID: 99}, {From: q.From, To: q.To, GoalID: 5, Experiment: "a b"}} {
		if _, err := eng.Experiments(ctx, scope, bad); !errors.Is(err, semantic.ErrInvalidQuery) {
			t.Errorf("%+v: err = %v, want ErrInvalidQuery", bad, err)
		}
	}
}
