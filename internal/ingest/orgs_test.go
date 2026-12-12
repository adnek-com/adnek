package ingest

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/session"
	"github.com/adnek-com/adnek/internal/sites"
)

type siteMap map[uint32]sites.Site

func (m siteMap) Lookup(_ context.Context, id uint32) (sites.Site, bool) {
	s, ok := m[id]
	return s, ok
}

// A queued event claiming another org than its site's is dropped (L3); unknown sites pass.
func TestVerifyOrgs(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	ev := func(org, site uint32, url string) event.Raw {
		r := raw(site, 1, t0, url)
		r.OrgID = org
		return r
	}
	w := &fakeWriter{}
	wk := NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log).VerifyOrgs(siteMap{1: {ID: 1, OrgID: 10}})
	if err := handle(wk, []event.Raw{ev(10, 1, "https://a/ok"), ev(99, 1, "https://a/forged"), ev(5, 7, "https://a/new-site")}); err != nil {
		t.Fatal(err)
	}
	if len(w.events) != 2 || w.events[0].URL == "https://a/forged" || w.events[1].URL == "https://a/forged" {
		t.Fatalf("written %d events (%v), want the forged one dropped", len(w.events), w.events)
	}
}
