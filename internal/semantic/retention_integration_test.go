//go:build integration

package semantic_test

import (
	"errors"
	"reflect"
	"strings"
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

// TestIntegrationRetention builds synthetic consented visitors over six weeks (ten weeks ago, so every period has
// ended) and checks exact cohort tables: first visit vs earlier history, goal and event entry and return, day and
// week granularity, cookieless visitors left out (and counted when nothing qualifies), user ids across devices,
// groups joined or per site, filters and org scoping. It also checks the user profile across two devices.
func TestIntegrationRetention(t *testing.T) {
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

	// W(n) is Monday 10:00 UTC of week n; week 0 starts ten weeks before this week.
	now := time.Now().UTC()
	thisMonday := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -((int(now.Weekday()) + 6) % 7))
	w0 := thisMonday.AddDate(0, 0, -70)
	W := func(n int) time.Time { return w0.AddDate(0, 0, 7*n).Add(10 * time.Hour) }
	day := func(n int) string { return w0.AddDate(0, 0, n).Format(time.DateOnly) }
	const user = "ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12"

	type visit struct {
		org, site uint32
		visitor   uint64
		at        time.Time
		consent   bool
		uid       string
		steps     []string // "pv /path", "ev name", "pv- /path" (no user id on this action)
	}
	pv := []string{"pv /"}
	visits := []visit{
		{1, 1, 1, W(0), true, "", []string{"pv /", "ev workout"}},
		{1, 1, 1, W(1), true, "", pv},
		{1, 1, 1, W(2), true, "", []string{"pv /", "ev workout"}},
		{1, 1, 1, W(3), true, "", pv},
		{1, 1, 2, W(0), true, "", []string{"pv /", "pv /signup"}}, // goal 5
		{1, 1, 2, W(2), true, "", pv},
		{1, 1, 3, W(1), true, "", []string{"pv /", "ev workout"}},
		{1, 1, 3, W(2), true, "", []string{"pv /", "ev workout"}},
		{1, 1, 4, W(1), true, "", pv},
		{1, 1, 5, W(0), false, "", pv}, // cookieless: never counted
		{1, 1, 5, W(1), false, "", pv},
		{1, 1, 6, W(-3), true, "", pv}, // first visit before the range
		{1, 1, 6, W(1), true, "", pv},
		{1, 1, 10, W(0), true, "", pv},
		{1, 2, 10, W(1), true, "", pv}, // the same consented person on the group's other member
		{2, 1, 1, W(1), true, "", pv},  // another org, same ids
		{1, 3, 8, W(0), true, user, pv},
		{1, 3, 9, W(1), true, user, pv}, // the same user on a second device
		{1, 3, 9, W(3), true, user, []string{"pv- /", "pv /account"}},
		{1, 3, 11, W(0), true, "", pv},
		{1, 3, 11, W(1), true, "", pv},
		{1, 4, 20, W(0), false, "", pv},
		{1, 4, 21, W(0), false, "", pv},
	}
	var events []event.Event
	for i, v := range visits {
		for k, s := range v.steps {
			kind, arg, _ := strings.Cut(s, " ")
			e := event.Event{OrgID: v.org, SiteID: v.site, Timestamp: v.at.Add(time.Duration(k) * time.Minute), EventID: uuid.New(),
				SessionID: uint64(1000 + i), VisitorID: v.visitor, Consent: v.consent, UserID: v.uid, Country: "DE", EntryPath: "/"}
			switch kind {
			case "ev":
				e.Type, e.Name = event.TypeEvent, arg
			case "pv-":
				e.Type, e.Path, e.UserID = event.TypePageview, arg, ""
			default:
				e.Type, e.Path = event.TypePageview, arg
			}
			events = append(events, e)
		}
	}
	if err := db.WriteEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	goals := goalList{{ID: 5, SiteID: 1, MatchType: sites.MatchPathEquals, MatchValue: "/signup"}}
	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	eng.UseGoals(&goals, time.Minute)

	type row struct {
		period string
		size   uint64
		ret    []uint64
	}
	run := func(name string, ids []uint32, q semantic.RetentionQuery, want ...row) *semantic.RetentionResult {
		t.Helper()
		if q.From == "" {
			q.From, q.To = day(0), day(13) // cohorts of weeks 0 and 1
		}
		if q.Periods == 0 {
			q.Periods = 4
		}
		res, err := eng.Retention(ctx, semantic.Scope{OrgID: 1, SiteIDs: ids, VisitorLevel: true}, q)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got []row
		for _, c := range res.Cohorts {
			r := row{period: c.Period, size: c.Size}
			for _, cell := range c.Cells {
				r.ret = append(r.ret, cell.Returned)
				if cell.Running {
					t.Errorf("%s: cell %s/%d is running ten weeks later", name, c.Period, cell.Period)
				}
			}
			got = append(got, r)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: cohorts = %v, want %v", name, got, want)
		}
		return res
	}

	// First visit, any visit: weeks 0 and 1. Visitor 6 visited before the range, visitor 5 is cookieless, org 2 and
	// site 2 are out of scope.
	res := run("first visit", []uint32{1}, semantic.RetentionQuery{},
		row{day(0), 3, []uint64{1, 2, 1, 0}}, row{day(7), 2, []uint64{1, 0, 0, 0}})
	if res.People != 5 || res.From != day(0) || res.To != day(13) || res.CookielessVisitors != nil {
		t.Errorf("first visit: %+v", res)
	}
	// Average week 1 = (1+1)/5, week 2 = 2/5.
	if len(res.Average) != 4 || res.Average[0].Rate != 0.4 || res.Average[1].Returned != 2 || res.Average[1].Rate != 0.4 {
		t.Errorf("average = %+v", res.Average)
	}
	// From in the middle of week 0 widens to its Monday.
	run("widened", []uint32{1}, semantic.RetentionQuery{From: day(3), To: day(9)},
		row{day(0), 3, []uint64{1, 2, 1, 0}}, row{day(7), 2, []uint64{1, 0, 0, 0}})
	// Event entry and return: visitor 1 (week 0, again week 2), visitor 3 (week 1, again week 2).
	workout := semantic.RetentionCondition{Type: "event_name", Value: "workout"}
	run("event", []uint32{1}, semantic.RetentionQuery{Entry: workout, Return: workout},
		row{day(0), 1, []uint64{0, 1, 0, 0}}, row{day(7), 1, []uint64{1, 0, 0, 0}})
	// Goal entry: visitor 2 signed up in week 0 and came back in week 2.
	run("goal", []uint32{1}, semantic.RetentionQuery{Entry: semantic.RetentionCondition{Type: "goal_id", Value: "5"}},
		row{day(0), 1, []uint64{0, 1, 0, 0}})
	// Days: the Monday cohort of week 0 returns on day 7 (visitor 1) and day 14 (visitors 1 and 2).
	d := run("days", []uint32{1}, semantic.RetentionQuery{From: day(0), To: day(0), Granularity: "day", Periods: 14},
		row{day(0), 3, []uint64{0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 2}})
	if d.Granularity != "day" || d.Periods != 14 {
		t.Errorf("days: %+v", d)
	}
	// A group: joined (the org shares consented ids), visitor 10 returns on the other member in week 1; per site it
	// is a new person there.
	run("group joined", []uint32{1, 2}, semantic.RetentionQuery{},
		row{day(0), 3, []uint64{2, 2, 1, 0}}, row{day(7), 2, []uint64{1, 0, 0, 0}})
	run("group per site", []uint32{1, 2}, semantic.RetentionQuery{PerSite: true},
		row{day(0), 3, []uint64{1, 2, 1, 0}}, row{day(7), 3, []uint64{1, 0, 0, 0}})
	// User ids: one person on two devices (by visitor they are two).
	run("by user", []uint32{3}, semantic.RetentionQuery{By: "user"}, row{day(0), 1, []uint64{1, 0, 1, 0}})
	run("by visitor", []uint32{3}, semantic.RetentionQuery{},
		row{day(0), 2, []uint64{1, 0, 0, 0}}, row{day(7), 1, []uint64{0, 1, 0, 0}})
	// Logged-in users shortcut: only visits with a user id count.
	run("signed in", []uint32{3}, semantic.RetentionQuery{Filters: []semantic.Filter{{Dimension: "signed_in", Op: "eq", Values: []string{"yes"}}}},
		row{day(0), 1, []uint64{0, 0, 0, 0}}, row{day(7), 1, []uint64{0, 1, 0, 0}})
	// Only cookieless visitors: nothing qualifies, and the result says how many could not be followed.
	empty := run("cookieless", []uint32{4}, semantic.RetentionQuery{})
	if empty.People != 0 || empty.CookielessVisitors == nil || *empty.CookielessVisitors != 2 {
		t.Errorf("cookieless: %+v", empty)
	}
	if u := run("cookieless by user", []uint32{4}, semantic.RetentionQuery{By: "user"}); u.CookielessVisitors != nil {
		t.Errorf("by user: cookieless count %v", *u.CookielessVisitors)
	}

	// User profile: three visits of one user id from two devices, whole visits (the action before the sign-in too).
	vl, err := semantic.NewVisitLog(eng, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	p, err := vl.User(ctx, 1, 3, user)
	if err != nil {
		t.Fatal(err)
	}
	if p.VisitCount != 3 || p.Visitors != 2 || p.Actions != 4 || p.UserID != user || !p.FirstSeen.Equal(W(0)) {
		t.Errorf("user profile = %+v", p)
	}
	for _, bad := range []struct {
		site uint32
		id   string
	}{{1, user}, {3, strings.Repeat("0", 64)}, {3, "not-a-hash"}} {
		if _, err := vl.User(ctx, 1, bad.site, bad.id); !errors.Is(err, semantic.ErrVisitNotFound) {
			t.Errorf("user %d/%s: err = %v", bad.site, bad.id, err)
		}
	}
}
