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
	"github.com/adnek-com/adnek/internal/privacy"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationGDPR finds a data subject by tracker visitor id, user id and custom property, exports their visits
// and erases them from events, sessions and ecommerce_items, leaving other visitors, sites and orgs alone.
func TestIntegrationGDPR(t *testing.T) {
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

	secret := []byte("test secret")
	uid := privacy.UserIDHash(secret, 1, "alice@example.com")
	t0 := time.Now().UTC().Add(-72 * time.Hour).Truncate(time.Hour)
	ev := func(org, site uint32, sid, vid uint64, at time.Time, typ string) event.Event {
		return event.Event{OrgID: org, SiteID: site, Timestamp: at, EventID: uuid.New(), SessionID: sid, VisitorID: vid,
			Type: typ, Path: "/", URL: "https://a.example/", Consent: true}
	}
	order := ev(1, 1, 2, 0xc8, t0.Add(-30*24*time.Hour+time.Minute), event.TypeOrder)
	order.Ecommerce = &event.Ecommerce{OrderID: "o-1", Revenue: 10, Items: []event.Item{{SKU: "s-1", Name: "Shirt", Price: 10, Quantity: 1}}}
	login := ev(1, 1, 3, 0x99, t0.Add(time.Hour), event.TypeEvent) // another browser, same user id
	login.UserID, login.Name = uid, "login"
	prop := ev(1, 1, 4, 0x77, t0.Add(2*time.Hour), event.TypeEvent)
	prop.Props, prop.Name = map[string]string{"customer_id": "c-42"}, "=cmd" // a formula-like name, kept as data
	// SEC-07: site 3 stored alice under former site group 7's hash (before 0.1.0).
	grouped := ev(1, 3, 10, 0x55, t0, event.TypeEvent)
	grouped.UserID = privacy.GroupUserIDHash(secret, 7, "alice@example.com")
	// SEC-07: site 4 stored alice under group 9's hash; group 9 has no member left (deleted or emptied).
	orphaned := ev(1, 4, 11, 0x56, t0, event.TypeEvent)
	orphaned.UserID = privacy.GroupUserIDHash(secret, 9, "alice@example.com")
	// Site 5 stored alice under the org's hash (cross-site visitors with user ids).
	shared := ev(1, 5, 12, 0x57, t0, event.TypeEvent)
	shared.UserID = privacy.OrgUserIDHash(secret, 1, "alice@example.com")
	if err := db.WriteEvents(ctx, []event.Event{
		ev(1, 1, 1, 0xc8, t0, event.TypePageview), ev(1, 1, 1, 0xc8, t0.Add(time.Minute), event.TypePageview),
		ev(1, 1, 2, 0xc8, t0.Add(-30*24*time.Hour+500*time.Millisecond), event.TypePageview), order, // a month earlier, other partition
		login, prop,
		ev(1, 1, 9, 0x01, t0, event.TypePageview), // someone else
		ev(1, 2, 7, 0xc8, t0, event.TypePageview), // same visitor id on a sibling site
		ev(2, 1, 8, 0xc8, t0, event.TypePageview), // same ids under another org
		grouped, orphaned, shared,
		// An error of the visitor that joined no visit; the subject's last row, with milliseconds (DATA-6).
		ev(1, 1, 0, 0xc8, t0.Add(3*time.Hour+1500*time.Millisecond), event.TypeException),
		ev(1, 1, 0, 0x01, t0.Add(3*time.Hour), event.TypeException), // someone else's: never part of the subject
	}); err != nil {
		t.Fatal(err)
	}

	vl, err := semantic.NewVisitLog(semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 30*time.Second), secret)
	if err != nil {
		t.Fatal(err)
	}
	find := func(q semantic.SubjectQuery) *semantic.Subject {
		t.Helper()
		s, err := vl.FindSubject(ctx, 1, 1, q)
		if err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		return s
	}
	byVID := semantic.SubjectQuery{By: semantic.SubjectVisitor, Value: "00000000000000C8"}
	s := find(byVID)
	if s.VisitCount != 2 || s.EventCount != 5 || len(s.Visits) != 2 || s.Truncated || s.VisitlessErrors != 1 || len(s.Visitless) != 1 {
		t.Fatalf("by visitor id: %d visits, %d events, %d listed", s.VisitCount, s.EventCount, len(s.Visits))
	}
	if s := find(semantic.SubjectQuery{By: semantic.SubjectUserID, Value: "alice@example.com"}); s.VisitCount != 1 || s.SessionIDs[0] != 3 {
		t.Fatalf("by user id: %+v", s.SessionIDs)
	}
	vlg, err := semantic.NewVisitLog(semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 30*time.Second), secret)
	if err != nil {
		t.Fatal(err)
	}
	alice := semantic.SubjectQuery{By: semantic.SubjectUserID, Value: "alice@example.com"}
	if s, err := vlg.FindSubject(ctx, 1, 5, alice); err != nil || s.VisitCount != 1 || s.SessionIDs[0] != 12 {
		t.Fatalf("by user id under the org hash: %+v %v", s, err)
	}
	if s, err := vlg.FindSubject(ctx, 1, 4, alice); err != nil || s.VisitCount != 0 {
		t.Fatalf("group 9 is unknown without UseGroupIDs: %+v %v", s, err)
	}
	vlg.UseGroupIDs(func(context.Context) (uint32, error) { return 9, nil }) // the highest site group id ever issued
	if s, err := vlg.FindSubject(ctx, 1, 4, alice); err != nil || s.VisitCount != 1 || s.SessionIDs[0] != 11 {
		t.Fatalf("by user id under the hash of a group without members: %+v %v", s, err)
	}
	if s, err := vlg.FindSubject(ctx, 1, 3, alice); err != nil || s.VisitCount != 1 || s.SessionIDs[0] != 10 {
		t.Fatalf("site 3 with UseGroupIDs: %+v %v", s, err)
	}
	if s := find(semantic.SubjectQuery{By: semantic.SubjectDimension, Dimension: "props.customer_id", Value: "c-42"}); s.VisitCount != 1 || s.SessionIDs[0] != 4 {
		t.Fatalf("by property: %+v", s.SessionIDs)
	}
	if _, err := vl.FindSubject(ctx, 1, 1, semantic.SubjectQuery{By: semantic.SubjectVisitor, Value: "not-an-id"}); !errors.Is(err, semantic.ErrInvalidQuery) {
		t.Fatalf("bad visitor id: %v", err)
	}
	// A visitor key from the visits log works too.
	if k := find(semantic.SubjectQuery{By: semantic.SubjectVisitor, Value: s.Visits[0].VisitorID}); k.VisitCount != 2 {
		t.Fatalf("by visitor key: %d visits", k.VisitCount)
	}

	events, items, err := vl.SubjectEvents(ctx, 1, 1, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 5 || len(items) != 1 || items[0].SKU != "s-1" || events[0].VisitID == "" || events[0].VisitID != items[0].VisitID ||
		events[4].Type != event.TypeException || events[4].VisitID != "" {
		t.Fatalf("export: %d events, %d items %+v", len(events), len(items), items)
	}

	if err := db.DeleteVisits(ctx, 1, 1, s.SessionIDs, s.Visitless, s.VisitorIDs); err != nil {
		t.Fatal(err)
	}
	if s := find(byVID); s.VisitCount != 0 || s.VisitlessErrors != 0 {
		t.Fatalf("after delete: %d visits, %d visitless errors", s.VisitCount, s.VisitlessErrors)
	}
	if s := find(semantic.SubjectQuery{By: semantic.SubjectVisitor, Value: "0000000000000001"}); s.VisitCount != 1 || s.VisitlessErrors != 1 {
		t.Fatalf("another visitor's visitless error went too: %+v", s)
	}
	count := func(table, where string, args ...any) (n uint64) {
		t.Helper()
		if err := db.Conn.QueryRow(ctx, "SELECT count() FROM "+table+" FINAL WHERE "+where, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, table := range []string{"events", "visits", "ecommerce_items"} {
		if n := count(table, "org_id = 1 AND site_id = 1 AND session_id IN (1, 2)"); n != 0 {
			t.Errorf("%s keeps %d rows of the erased visits", table, n)
		}
	}
	if count("events", "org_id = 1 AND site_id = 1") != 4 || count("events", "site_id = 2") != 1 || count("events", "org_id = 2") != 1 ||
		count("visits", "org_id = 1 AND site_id = 1") != 3 {
		t.Error("deletion touched other visits, sites or orgs")
	}
}
