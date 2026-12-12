package ingest

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/session"
	"github.com/adnek-com/adnek/internal/sites"
)

type geoEnricher struct{ fakeEnricher }

func (g geoEnricher) Enrich(r event.Raw) event.Event {
	ev := g.fakeEnricher.Enrich(r)
	ev.Country, ev.Region, ev.City = "DE", "DE-BE", "Berlin"
	return ev
}

// location_detail cuts the stored location per site; unknown sites keep the city.
func TestLimitLocation(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	with := func(detail string) sites.Site {
		p := sites.DefaultPrivacy()
		p.LocationDetail = detail
		return sites.Site{OrgID: 1, Privacy: &p}
	}
	reg := siteMap{1: with(sites.LocationCountry), 2: with(sites.LocationRegion), 3: with(sites.LocationCity)}
	w := &fakeWriter{}
	wk := NewWorker(w, session.NewMemory(30*time.Minute, 0), geoEnricher{}, log).VerifyOrgs(reg)
	batch := []event.Raw{raw(1, 1, t0, "https://a/"), raw(2, 2, t0, "https://a/"), raw(3, 3, t0, "https://a/"), raw(4, 4, t0, "https://a/")}
	for i := range batch {
		batch[i].OrgID = 1
	}
	if err := handle(wk, batch); err != nil {
		t.Fatal(err)
	}
	want := map[uint32][3]string{1: {"DE", "", ""}, 2: {"DE", "DE-BE", ""}, 3: {"DE", "DE-BE", "Berlin"}, 4: {"DE", "DE-BE", "Berlin"}}
	for _, e := range w.events {
		if got := [3]string{e.Country, e.Region, e.City}; got != want[e.SiteID] {
			t.Errorf("site %d: location %v, want %v", e.SiteID, got, want[e.SiteID])
		}
	}
}
