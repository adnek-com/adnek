package ingest

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/session"
)

// A visitor lands cookieless with a campaign, consents, and navigates: the consented pageview carries the cookieless
// id as alias, so it continues the visit (one session, the campaign kept) and the alias is never stored.
func TestHandleAdoptsCookielessVisit(t *testing.T) {
	fw := &fakeWriter{}
	w := NewWorker(fw, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	land := raw(1, 0xc0ffee, t0, "https://shop.de/?utm_source=news&utm_campaign=spring")
	next := raw(1, 0xc8, t0.Add(time.Minute), "https://shop.de/pricing")
	next.Referrer = "https://shop.de/?utm_source=news&utm_campaign=spring"
	next.Props = map[string]string{session.AliasProp: "c0ffee", "plan": "pro"}
	if err := handle(w, []event.Raw{land}); err != nil {
		t.Fatal(err)
	}
	if err := handle(w, []event.Raw{next}); err != nil {
		t.Fatal(err)
	}
	a, b := fw.events[0], fw.events[1]
	if a.SessionID != b.SessionID || b.UTMCampaign != "spring" || b.Channel != "campaign" || b.EntryPath != "/" {
		t.Errorf("consented pageview = session %d %s/%s entry %s, want session %d campaign/spring entry /",
			b.SessionID, b.Channel, b.UTMCampaign, b.EntryPath, a.SessionID)
	}
	if _, ok := next.Props[session.AliasProp]; ok || next.Props["plan"] != "pro" {
		t.Errorf("props after ingest = %q, want the alias removed and plan kept", next.Props)
	}
}
