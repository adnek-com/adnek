//go:build integration

package semantic_test

import (
	"context"
	"reflect"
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

type ruleList []sites.ChannelRule

func (r *ruleList) ChannelRules(context.Context, uint32) ([]sites.ChannelRule, error) { return *r, nil }

// TestIntegrationAttribution: multi-visit journeys of consented visitors and user ids are credited per model; a
// cookieless visitor keeps the converting visit; custom channel rules apply as a dimension and as an attribution key.
func TestIntegrationAttribution(t *testing.T) {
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

	type visit struct {
		session, visitor uint64
		at               string // 2006-01-02
		consent          bool
		uid              string
		channel, medium  string
		campaign         string
		signup           bool
		order            float64
	}
	// A consented (visitor 100): influencer campaign → blog referral → direct signup on 03-20.
	// B consented (visitor 200): social on 01-01 (outside 30 days, inside 90), search on 02-25, direct signup on 03-21
	//   with a user id only in the converting visit.
	// C cookieless (visitor 300, then 301 the next day: ids rotate): search on 03-05, direct signup on 03-15.
	// D cookieless with a user id in both visits: social on 03-02, direct signup and an order on 03-12.
	// E cookieless, one converting visit outside the period (02-10): not counted.
	visits := []visit{
		{session: 11, visitor: 100, at: "2026-03-01", consent: true, channel: "campaign", medium: "Influencer", campaign: "spring"},
		{session: 12, visitor: 100, at: "2026-03-10", consent: true, channel: "other_websites", campaign: "Spring 'SALE' 2026"},
		{session: 13, visitor: 100, at: "2026-03-20", consent: true, channel: "direct", signup: true},
		{session: 19, visitor: 200, at: "2026-01-01", consent: true, channel: "social"},
		{session: 21, visitor: 200, at: "2026-02-25", consent: true, channel: "search"},
		{session: 22, visitor: 200, at: "2026-03-21", consent: true, uid: "hash-b", channel: "direct", signup: true},
		{session: 31, visitor: 300, at: "2026-03-05", channel: "search"},
		{session: 32, visitor: 301, at: "2026-03-15", channel: "direct", signup: true},
		{session: 41, visitor: 401, at: "2026-03-02", uid: "hash-d", channel: "social"},
		{session: 42, visitor: 402, at: "2026-03-12", uid: "hash-d", channel: "direct", signup: true, order: 99.5},
		{session: 51, visitor: 500, at: "2026-02-10", channel: "search", signup: true},
	}
	var evs []event.Event
	for _, v := range visits {
		day, _ := time.Parse("2006-01-02", v.at)
		e := event.Event{OrgID: 1, SiteID: 1, Timestamp: day.Add(10 * time.Hour), EventID: uuid.New(), SessionID: v.session, VisitorID: v.visitor,
			UserID: v.uid, Consent: v.consent, Type: event.TypePageview, Path: "/", URL: "https://example.com/", EntryPath: "/",
			Channel: v.channel, UTMMedium: v.medium, UTMCampaign: v.campaign}
		evs = append(evs, e)
		if v.signup {
			e.EventID, e.Timestamp, e.Type, e.Name = uuid.New(), e.Timestamp.Add(time.Minute), event.TypeEvent, "signup"
			evs = append(evs, e)
		}
		if v.order > 0 {
			e.EventID, e.Timestamp, e.Type, e.Name = uuid.New(), e.Timestamp.Add(time.Minute), event.TypeOrder, ""
			e.Ecommerce = &event.Ecommerce{OrderID: "o-1", Revenue: v.order}
			evs = append(evs, e)
		}
	}
	if err := db.WriteEvents(ctx, evs); err != nil {
		t.Fatal(err)
	}

	ten := 10.0
	goals := goalList{{ID: 2, OrgID: 1, SiteID: 1, Name: "Signup", MatchType: sites.MatchEventName, MatchValue: "signup", Value: &ten}}
	rules := ruleList{
		{Name: "Influencer", Conditions: []sites.ChannelCondition{{Field: "utm_medium", Op: "eq", Value: "influencer"}}},
		{Name: "Quoted 'name'", Conditions: []sites.ChannelCondition{{Field: "utm_campaign", Op: "contains", Value: "'sale'"}}},
		{Name: `x'); DROP TABLE events; --`, Conditions: []sites.ChannelCondition{{Field: "utm_campaign", Op: "eq", Value: `') OR 1=1 --`}}},
	}
	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 20*time.Second)
	eng.UseGoals(&goals, time.Minute)
	eng.UseChannelRules(&rules, time.Minute)

	attr := func(q semantic.AttributionQuery) *semantic.Attribution {
		t.Helper()
		q.From, q.To = "2026-03-01", "2026-03-31"
		res, err := eng.Attribution(ctx, 1, []uint32{1}, q)
		if err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		return res
	}
	rows := func(a *semantic.Attribution) map[string][2]float64 {
		out := map[string][2]float64{}
		for _, r := range a.Rows {
			out[r.Value] = [2]float64{r.Conversions, r.Revenue}
		}
		return out
	}
	check := func(name string, got, want map[string][2]float64) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}

	a := attr(semantic.AttributionQuery{Conversion: "goal:2", Model: semantic.ModelFirstTouch})
	if a.Conversions != 4 || a.Identified != 3 || a.MultiVisit != 3 || a.Revenue != 40 || !a.HasRevenue || a.Truncated {
		t.Errorf("first touch totals = %+v", a)
	}
	check("first touch", rows(a), map[string][2]float64{"campaign": {1, 10}, "search": {1, 10}, "direct": {1, 10}, "social": {1, 10}})
	check("default model (last non-direct)", rows(attr(semantic.AttributionQuery{Conversion: "goal:2"})),
		map[string][2]float64{"other_websites": {1, 10}, "search": {1, 10}, "direct": {1, 10}, "social": {1, 10}})
	check("visit", rows(attr(semantic.AttributionQuery{Model: semantic.ModelVisit})), map[string][2]float64{"direct": {4, 0}})
	check("linear", rows(attr(semantic.AttributionQuery{Conversion: "goal:2", Model: semantic.ModelLinear})),
		map[string][2]float64{"direct": {2.33, 23.33}, "search": {0.5, 5}, "social": {0.5, 5}, "campaign": {0.33, 3.33}, "other_websites": {0.33, 3.33}})
	check("position based", rows(attr(semantic.AttributionQuery{Conversion: "goal:2", Model: semantic.ModelPositionBased})),
		map[string][2]float64{"direct": {2.4, 24}, "search": {0.5, 5}, "social": {0.5, 5}, "campaign": {0.4, 4}, "other_websites": {0.2, 2}})
	check("last touch", rows(attr(semantic.AttributionQuery{Model: semantic.ModelLastTouch})), map[string][2]float64{"direct": {4, 0}})
	// Time decay, half-life 7: A (19, 10, 0 days) campaign 0.10, other_websites 0.24; B (24, 0) search 0.08; D (10, 0)
	// social 0.27; the converting (direct) visits keep the rest. A half-life of 1 day nearly reduces it to the visit.
	td := attr(semantic.AttributionQuery{Conversion: "goal:2", Model: semantic.ModelTimeDecay})
	check("time decay", rows(td), map[string][2]float64{"direct": {3.3, 33}, "search": {0.08, 0.85}, "social": {0.27, 2.71},
		"campaign": {0.1, 1}, "other_websites": {0.24, 2.44}})
	if td.HalfLifeDays != 7 || td.Conversions != 4 {
		t.Errorf("time decay totals = %+v", td)
	}
	if r := rows(attr(semantic.AttributionQuery{Model: semantic.ModelTimeDecay, HalfLife: 1})); r["direct"][0] < 3.99 {
		t.Errorf("time decay, half-life 1 = %v", r)
	}
	check("first touch, 90 days", rows(attr(semantic.AttributionQuery{Conversion: "goal:2", Model: semantic.ModelFirstTouch, Lookback: 90})),
		map[string][2]float64{"campaign": {1, 10}, "social": {2, 20}, "direct": {1, 10}})
	check("custom channel, first touch", rows(attr(semantic.AttributionQuery{Conversion: "goal:2", Model: semantic.ModelFirstTouch, Dimension: "custom_channel"})),
		map[string][2]float64{"Influencer": {1, 10}, "search": {1, 10}, "direct": {1, 10}, "social": {1, 10}})
	o := attr(semantic.AttributionQuery{Conversion: "orders", Model: semantic.ModelFirstTouch})
	check("orders", rows(o), map[string][2]float64{"social": {1, 99.5}})
	if o.Conversions != 1 || o.Revenue != 99.5 || !o.HasRevenue {
		t.Errorf("orders totals = %+v", o)
	}
	if c := attr(semantic.AttributionQuery{}); c.Conversions != 4 || c.HasRevenue {
		t.Errorf("any goal = %+v", c)
	}

	// custom_channel as a query dimension: rules in order, quotes matched as text, unmatched visits keep their channel.
	res, err := eng.Run(ctx, semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}, semantic.Query{SiteIDs: []uint32{1}, From: "2025-12-01", To: "2026-03-31",
		Metrics: []string{"visits"}, Dimensions: []string{"custom_channel"}, Sort: []semantic.Sort{{Field: "custom_channel"}}})
	if err != nil {
		t.Fatal(err)
	}
	want := [][]any{{"Influencer", uint64(1)}, {"Quoted 'name'", uint64(1)}, {"direct", uint64(4)}, {"search", uint64(3)}, {"social", uint64(2)}}
	if !reflect.DeepEqual(res.Rows, want) {
		t.Errorf("visits by custom_channel = %v, want %v", res.Rows, want)
	}
	res, err = eng.Run(ctx, semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}, semantic.Query{SiteIDs: []uint32{1}, From: "2026-03-01", To: "2026-03-31",
		Metrics: []string{"visits", "goal:2:conversions"}, Filters: []semantic.Filter{{Dimension: "custom_channel", Op: "eq", Values: []string{"Influencer"}}}})
	if err != nil || !reflect.DeepEqual(res.Rows, [][]any{{uint64(1), uint64(0)}}) {
		t.Errorf("filter custom_channel = %v, %v", res, err)
	}
	// A rule change applies to the whole history once the cache is dropped.
	rules = rules[:0]
	eng.ForgetChannelRules(1)
	res, err = eng.Run(ctx, semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}, semantic.Query{SiteIDs: []uint32{1}, From: "2026-03-01", To: "2026-03-01",
		Metrics: []string{"visits"}, Dimensions: []string{"custom_channel"}})
	if err != nil || !reflect.DeepEqual(res.Rows, [][]any{{"campaign", uint64(1)}}) {
		t.Errorf("without rules = %v, %v", res, err)
	}
}
