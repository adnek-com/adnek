package collector

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

// TestAcceptServer: store notification events go through the collector's rules as a backend's for their site only:
// the subscription amount, no host check, nothing of the store's request (address, user agent) for the visitor, and
// a refused queue asks for a retry.
func TestAcceptServer(t *testing.T) {
	pub := &fakePub{}
	now := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	c := New(Options{Sites: fakeSites{7: {ID: 7, OrgID: 9, Kind: sites.KindApp, Domain: "com.example.shop", Currency: "EUR"},
		8: {ID: 8, OrgID: 9, Domain: "other.example"}}, Salts: &fakeSalts{}, Publisher: pub,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now }})
	r := httptest.NewRequest(http.MethodPost, "/api/v1/store/apple/x", nil)
	r.RemoteAddr = "17.0.0.1:443" // the store's server
	r.Header.Set("User-Agent", "AppStore/1.0")
	w := event.WireEvent{Site: 7, Type: event.TypeEvent, Name: event.SubscriptionRenewed, URL: "app://com.example.shop/",
		Props: map[string]string{event.PropPlan: "pro", event.PropAmount: "9.99", event.PropCurrency: "EUR"},
		TS:    now.Add(-time.Hour).UnixMilli(), EID: "3b241101-e2bb-4255-8caf-4136c566a962", SDK: "app-store/1"}
	if retry, err := c.AcceptServer(r, 7, []event.WireEvent{w}); err != nil || retry {
		t.Fatalf("accept = %v, %v", retry, err)
	}
	ev := pub.evs[0]
	if ev.SiteID != 7 || ev.Name != event.SubscriptionRenewed || ev.Ecommerce == nil || ev.Ecommerce.Revenue != 9.99 ||
		ev.IP != "" || ev.UserAgent != "" || !ev.Timestamp.Equal(now.Add(-time.Hour)) || ev.SDK != "app-store/1" {
		t.Errorf("raw = %+v", ev)
	}
	w.Site = 8 // another site than the endpoint's
	if retry, err := c.AcceptServer(r, 7, []event.WireEvent{w}); err == nil || retry {
		t.Errorf("other site: %v, %v", retry, err)
	}
	w.Site, pub.err = 7, errors.New("queue down")
	if retry, err := c.AcceptServer(r, 7, []event.WireEvent{w}); err == nil || !retry {
		t.Errorf("queue down: %v, %v", retry, err)
	}
}
