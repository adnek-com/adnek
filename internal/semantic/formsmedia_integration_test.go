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

// TestIntegrationFormsMedia checks the forms report (counts, rates, per-field funnel with drop-off and hesitation) and
// the media report (page loads folded by mid: largest time watched, progress reached), and that both stay passive:
// a visit with only a pageview and form or media events still bounces.
func TestIntegrationFormsMedia(t *testing.T) {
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

	at, _ := time.Parse(time.DateOnly, "2026-03-10")
	var evs []event.Event
	n := 0
	add := func(session uint64, typ, name string, value float64, props map[string]string) {
		n++
		evs = append(evs, event.Event{OrgID: 1, SiteID: 1, Timestamp: at.Add(time.Duration(n) * time.Second), EventID: uuid.New(),
			SessionID: session, VisitorID: session, Type: typ, Name: name, Path: "/signup", Value: value, Props: props})
	}
	form := func(s uint64, action string, value float64, props map[string]string) {
		p := map[string]string{event.PropAction: action}
		for k, v := range props {
			p[k] = v
		}
		add(s, event.TypeForm, "signup", value, p)
	}
	// Three views, two starters: one submits after 20 s, one abandons in the password field.
	for s := uint64(1); s <= 3; s++ {
		add(s, event.TypePageview, "", 0, nil)
		form(s, "view", 0, nil)
	}
	form(1, "start", 0, nil)
	form(1, "submit", 20, map[string]string{"f.email": "4000,1000,2,1,0,0", "f.password": "2000,,1,0,1,1"})
	form(2, "start", 0, nil)
	form(2, "abandon", 9, map[string]string{event.PropLast: "password", "f.email": "2000,3000,1,0,0,0", "f.password": "1000,500,1,0,0,1"})

	// One video in two page loads: the first watched 30 s then 50 s (largest counts), reaching 50 %; the second only seen.
	media := func(s uint64, mid, action string, value float64, extra map[string]string) {
		p := map[string]string{event.PropAction: action, event.PropMediaID: mid, "kind": "video", "title": "Intro", event.PropLength: "100"}
		for k, v := range extra {
			p[k] = v
		}
		add(s, event.TypeMedia, "https://cdn.example/intro.mp4", value, p)
	}
	media(1, "a", "impression", 0, nil)
	media(1, "a", "play", 0, nil)
	media(1, "a", "progress", 25, map[string]string{event.PropProgress: "25"})
	media(1, "a", "time", 30, map[string]string{"pauses": "1"})
	media(1, "a", "progress", 50, map[string]string{event.PropProgress: "50", "pauses": "1"})
	media(1, "a", "time", 50, map[string]string{"pauses": "1", "seeks": "2"})
	media(3, "b", "impression", 0, nil)
	if err := db.WriteEvents(ctx, evs); err != nil {
		t.Fatal(err)
	}

	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	q := semantic.FormsQuery{From: "2026-03-10", To: "2026-03-10", Timezone: "UTC"}
	f := func(v float64) *float64 { return &v }
	rep, err := eng.Forms(ctx, 1, 1, q)
	if err != nil {
		t.Fatal(err)
	}
	row := semantic.FormRow{Form: "signup", Page: "/signup", Views: 3, Starters: 2, StartRate: f(66.7), Submissions: 1, Abandons: 1,
		ConversionRate: f(50), AvgSecondsSubmit: f(20)}
	if want := (semantic.FormsReport{Forms: []semantic.FormRow{row}}); !reflect.DeepEqual(*rep, want) {
		t.Errorf("forms\n got %+v\nwant %+v", *rep, want)
	}
	q.Form = "signup"
	rep, err = eng.Forms(ctx, 1, 1, q)
	if err != nil {
		t.Fatal(err)
	}
	fields := []semantic.FormField{
		{Field: "email", Position: 0, Reached: 2, DropOffs: 0, DropOffRate: f(0), AvgSeconds: f(3), AvgHesitationSeconds: f(2), Refocuses: 1, Corrections: 1},
		{Field: "password", Position: 1, Reached: 2, DropOffs: 1, DropOffRate: f(50), AvgSeconds: f(1.5), AvgHesitationSeconds: f(0.5), Invalid: 1},
	}
	if want := (semantic.FormsReport{Forms: []semantic.FormRow{row}, Fields: fields}); !reflect.DeepEqual(*rep, want) {
		t.Errorf("form detail\n got %+v\nwant %+v", *rep, want)
	}

	mr, err := eng.Media(ctx, 1, 1, semantic.MediaQuery{From: "2026-03-10", To: "2026-03-10", Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	wantMedia := semantic.MediaRow{Media: "https://cdn.example/intro.mp4", Title: "Intro", Kind: "video", LengthSeconds: 100, Impressions: 2,
		Plays: 1, PlayRate: f(50), Reached25: 1, Reached50: 1, CompletionRate: f(0), WatchSeconds: 50, AvgWatch: f(50), Pauses: 1, Seeks: 2}
	if want := (semantic.MediaReport{Media: []semantic.MediaRow{wantMedia}}); !reflect.DeepEqual(*mr, want) {
		t.Errorf("media\n got %+v\nwant %+v", *mr, want)
	}

	// Passive: the three visits each have one action (the pageview), so all bounce.
	res, err := eng.Run(ctx, semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}, semantic.Query{SiteIDs: []uint32{1}, From: "2026-03-10",
		To: "2026-03-10", Metrics: []string{"bounce_rate"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Rows[0][0]; got != float64(100) {
		t.Errorf("bounce rate = %v, want 100 (form and media events are no actions)", got)
	}
}
