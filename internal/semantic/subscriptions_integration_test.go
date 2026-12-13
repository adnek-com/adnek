//go:build integration

package semantic_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationSubscriptions checks the Subscriptions report: counts in the period, trial-to-paid and churn rate,
// revenue net of refunds, and active subscriptions and MRR at the period's end from payments of up to a year before.
func TestIntegrationSubscriptions(t *testing.T) {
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

	var evs []event.Event
	vid := uint64(0)
	add := func(site uint32, day, name, plan, interval string, amount float64) {
		at, _ := time.Parse(time.DateOnly, day)
		vid++
		e := event.Event{OrgID: 1, SiteID: site, Timestamp: at.Add(12 * time.Hour), EventID: uuid.New(), SessionID: vid, VisitorID: vid,
			Type: event.TypeEvent, Name: name, Props: map[string]string{event.PropPlan: plan, event.PropInterval: interval}}
		if amount != 0 {
			e.Ecommerce = &event.Ecommerce{Revenue: amount, Currency: "EUR"}
		}
		evs = append(evs, e)
	}
	// pro, monthly 10: a start before the period (active at its start, lapsed by its end), a renewal in it, one of two
	// trials converted.
	add(1, "2026-02-20", event.SubscriptionStarted, "pro", "month", 10)
	add(1, "2026-03-20", event.SubscriptionRenewed, "pro", "month", 10)
	add(1, "2026-03-02", event.TrialStarted, "pro", "", 0)
	add(1, "2026-03-09", event.TrialConverted, "pro", "month", 10)
	add(1, "2026-03-03", event.TrialStarted, "pro", "", 0)
	// team, yearly 120: started last June (active all period), cancelled, and one payment refunded.
	add(1, "2025-06-01", event.SubscriptionStarted, "team", "year", 120)
	add(1, "2026-03-15", event.SubscriptionCancelled, "team", "year", 0)
	add(1, "2026-03-16", event.SubscriptionRefunded, "team", "year", 120)
	// basic: a weekly payment long before the period, outside the lookback: no row.
	add(1, "2025-01-01", event.SubscriptionRenewed, "basic", "week", 3)
	// Another site and a plain event: not counted.
	add(2, "2026-03-10", event.SubscriptionStarted, "pro", "month", 10)
	add(1, "2026-03-10", "signup", "pro", "month", 0)
	if err := db.WriteEvents(ctx, evs); err != nil {
		t.Fatal(err)
	}

	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	rep, err := eng.Subscriptions(ctx, 1, 1, semantic.SubscriptionsQuery{From: "2026-03-01", To: "2026-03-31", Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	pct := func(v float64) *float64 { return &v }
	want := semantic.SubscriptionsReport{
		Totals: semantic.SubscriptionFigures{NewSubscriptions: 1, Trials: 2, TrialConversions: 1, TrialToPaidRate: pct(50),
			Renewals: 1, Cancellations: 1, ChurnRate: pct(50), Refunds: 1, Revenue: -100, Active: 3, MRR: 20},
		Plans: []semantic.SubscriptionFigures{
			{Plan: "pro", NewSubscriptions: 1, Trials: 2, TrialConversions: 1, TrialToPaidRate: pct(50), Renewals: 1, ChurnRate: pct(0),
				Revenue: 20, Active: 2, MRR: 20},
			{Plan: "team", Cancellations: 1, ChurnRate: pct(100), Refunds: 1, Revenue: -120, Active: 1, MRR: 0},
		},
	}
	if !reflect.DeepEqual(*rep, want) {
		t.Errorf("report\n got %+v\nwant %+v", *rep, want)
	}

	// A period without events: empty plans, no rates.
	empty, err := eng.Subscriptions(ctx, 1, 1, semantic.SubscriptionsQuery{From: "2020-01-01", To: "2020-01-31", Timezone: "UTC"})
	if err != nil || len(empty.Plans) != 0 || empty.Totals.TrialToPaidRate != nil || empty.Totals.ChurnRate != nil {
		t.Errorf("empty = %+v, %v", empty, err)
	}
	if _, err := eng.Subscriptions(ctx, 1, 1, semantic.SubscriptionsQuery{From: "2026-03-31", To: "2026-03-01"}); err == nil {
		t.Error("an inverted range must fail")
	}
}
