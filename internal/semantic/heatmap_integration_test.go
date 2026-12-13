//go:build integration

package semantic_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationHeatmap writes heatmap events through the ClickHouse writer and reads them back: pages, totals,
// elements, scroll reach, points per kind and device, org/site scoping, then site deletion.
func TestIntegrationHeatmap(t *testing.T) {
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

	at := time.Date(2026, 3, 10, 9, 15, 0, 0, time.UTC)
	ev := func(org, site uint32, page, device string, h event.Heatmap) event.Raw {
		h.Device = device
		return event.Raw{EventID: uuid.New(), OrgID: org, SiteID: site, Timestamp: at, Type: event.TypeHeatmap, URL: page, Heatmap: &h}
	}
	buy := event.HeatmapPoint{Selector: "#buy", X: 50, Y: 50, PX: 500, PY: 900}
	nav := event.HeatmapPoint{Selector: "body>nav>a", X: 10, Y: 20, PX: 100, PY: 20}
	events := []event.Raw{
		// three page views of /p on desktop: reach 30, 60 (in two steps) and 100
		ev(1, 1, "https://a.example/p", "desktop", event.Heatmap{Clicks: []event.HeatmapPoint{buy, buy, nav}, ReachTo: 30}),
		ev(1, 1, "https://a.example/p", "desktop", event.Heatmap{Clicks: []event.HeatmapPoint{buy}, ReachTo: 40}),
		ev(1, 1, "https://a.example/p", "desktop", event.Heatmap{ReachFrom: 40, ReachTo: 60,
			Moves: []event.HeatmapPoint{{PX: 330, PY: 400, N: 3}}}),
		ev(1, 1, "https://a.example/p", "desktop", event.Heatmap{ReachTo: 100}),
		ev(1, 1, "https://a.example/p", "mobile", event.Heatmap{Clicks: []event.HeatmapPoint{nav}, ReachTo: 50}),
		ev(1, 1, "https://a.example/", "desktop", event.Heatmap{ReachTo: 100}),
		ev(1, 2, "https://b.example/p", "desktop", event.Heatmap{Clicks: []event.HeatmapPoint{nav}, ReachTo: 100}), // other site
	}
	if err := db.WriteHeatmaps(ctx, events); err != nil {
		t.Fatal(err)
	}
	if err := db.WriteHeatmaps(ctx, events); err != nil { // a retried write is dropped (deduplication token)
		t.Fatal(err)
	}
	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	q := semantic.HeatmapQuery{From: "2026-03-10", To: "2026-03-10", Timezone: "Europe/Berlin"}
	h, err := eng.Heatmap(ctx, 1, 1, q)
	if err != nil {
		t.Fatal(err)
	}
	if h.URL != "https://a.example/p" || h.Views != 3 || h.Clicks != 4 || len(h.Pages) != 2 || h.Pages[0].Views != 4 {
		t.Fatalf("heatmap %+v", h)
	}
	if len(h.Elements) != 2 || h.Elements[0] != (semantic.HeatmapElement{Selector: "#buy", Clicks: 3, Share: 0.75}) {
		t.Errorf("elements %+v", h.Elements)
	}
	wantReach := []uint64{3, 3, 3, 2, 2, 2, 1, 1, 1, 1} // 10 … 100 %
	for i, r := range h.Scroll {
		if r.Depth != 10*(i+1) || r.Views != wantReach[i] {
			t.Errorf("scroll %+v, want %d views", r, wantReach[i])
		}
	}
	if len(h.Points) != 2 || h.Points[0] != (semantic.HeatmapPoint{Selector: "#buy", X: 50, Y: 50, PX: 500, PY: 900, N: 3}) {
		t.Errorf("click points %+v", h.Points)
	}
	q.Type, q.URL = "move", "https://a.example/p"
	if h, err = eng.Heatmap(ctx, 1, 1, q); err != nil || len(h.Points) != 1 || h.Points[0].N != 3 || h.Points[0].PX != 330 {
		t.Errorf("move points %+v %v", h, err)
	}
	q.Type, q.Device = "", "mobile"
	if h, err = eng.Heatmap(ctx, 1, 1, q); err != nil || h.Views != 1 || h.Clicks != 1 || h.Scroll[4].Views != 1 || h.Scroll[5].Views != 0 {
		t.Errorf("mobile %+v %v", h, err)
	}
	if h, err = eng.Heatmap(ctx, 9, 1, q); err != nil || len(h.Pages) != 0 || h.URL != "https://a.example/p" || h.Views != 0 {
		t.Errorf("other org %+v %v", h, err)
	}
	if err := db.DeleteSiteEvents(ctx, 1, 1); err != nil {
		t.Fatal(err)
	}
	if h, err = eng.Heatmap(ctx, 1, 1, semantic.HeatmapQuery{From: "2026-03-10", To: "2026-03-10"}); err != nil || len(h.Pages) != 0 {
		t.Errorf("after site deletion %+v %v", h, err)
	}
}
