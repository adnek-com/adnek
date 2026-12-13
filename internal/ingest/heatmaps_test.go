package ingest

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/session"
)

type fakeHeatmaps struct{ events []event.Raw }

func (f *fakeHeatmaps) WriteHeatmaps(_ context.Context, evs []event.Raw) error {
	f.events = append(f.events, evs...)
	return nil
}

// Heatmap events go to the heatmap writer, never to events or a visit.
func TestHeatmapsSplit(t *testing.T) {
	w, hm := &fakeWriter{}, &fakeHeatmaps{}
	store := session.NewMemory(30*time.Minute, 0)
	wk := NewWorker(w, store, fakeEnricher{}, slog.New(slog.NewTextHandler(io.Discard, nil))).StoreHeatmaps(hm)
	at := time.Date(2026, 5, 1, 10, 30, 0, 0, time.UTC)
	batch := []event.Raw{
		{EventID: uuid.New(), SiteID: 1, Timestamp: at, Type: event.TypePageview, URL: "https://a.de/", VisitorID: 7},
		{EventID: uuid.New(), SiteID: 1, Timestamp: at, Type: event.TypeHeatmap, URL: "https://a.de/",
			Heatmap: &event.Heatmap{Device: "desktop", Clicks: []event.HeatmapPoint{{Selector: "a", PX: 1, PY: 2}}, ReachTo: 30}},
	}
	if err := handle(wk, batch); err != nil {
		t.Fatal(err)
	}
	if len(w.events) != 1 || w.events[0].Type != event.TypePageview {
		t.Fatalf("events written: %+v", w.events)
	}
	if len(hm.events) != 1 {
		t.Fatalf("heatmap events written: %d", len(hm.events))
	}
	rows := event.HeatmapRows(hm.events[0])
	if len(rows) != 2 || rows[0].Kind != event.HeatmapClick || rows[1].Kind != event.HeatmapScroll || rows[1].ReachTo != 30 ||
		!rows[0].Hour.Equal(at.Truncate(time.Hour)) {
		t.Errorf("rows %+v", rows)
	}
}
