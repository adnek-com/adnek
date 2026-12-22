package ingest

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/session"
)

// fakeRates: 1 EUR = 1.25 USD = 0.8 GBP on every day; no other currency.
type fakeRates struct{}

func (fakeRates) Rate(from, to string, _ time.Time) (float64, bool) {
	euro := map[string]float64{"EUR": 1, "USD": 1.25, "GBP": 0.8}
	f, ok1 := euro[from]
	g, ok2 := euro[to]
	return g / f, ok1 && ok2
}

func TestConvertCurrencies(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	order := func(id, cur string) event.Raw {
		r := raw(1, 1, t0, "https://shop.de/thanks")
		r.Type = event.TypeOrder
		r.Ecommerce = &event.Ecommerce{OrderID: id, Revenue: 125, Tax: 25, Shipping: 10.01, Currency: "EUR", OriginalCurrency: cur,
			Items: []event.Item{{SKU: "a", Price: 100, Quantity: 1}}}
		return r
	}
	inEUR := order("eur", "")
	w := &fakeWriter{}
	if err := handle(NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log).ConvertCurrencies(fakeRates{}),
		[]event.Raw{order("usd", "USD"), inEUR, order("ars", "ARS")}); err != nil {
		t.Fatal(err)
	}
	got := map[string]*event.Ecommerce{}
	for _, e := range w.events {
		got[e.Ecommerce.OrderID] = e.Ecommerce
	}
	if ec := got["usd"]; ec.Revenue != 100 || ec.Tax != 20 || ec.Shipping != 8.008 || ec.Items[0].Price != 80 ||
		ec.OriginalRevenue != 125 || ec.OriginalCurrency != "USD" || ec.FXRate != 0.8 || ec.Currency != "EUR" {
		t.Errorf("usd order: %+v", ec)
	}
	if ec := got["eur"]; ec.Revenue != 125 || ec.FXRate != 0 || ec.OriginalRevenue != 0 {
		t.Errorf("an order in the site currency is not converted: %+v", ec)
	}
	// No rate: amounts are 0 (never summed as if they were in the site currency), the original is kept.
	if ec := got["ars"]; ec.Revenue != 0 || ec.Tax != 0 || ec.OriginalRevenue != 125 || ec.FXRate != 0 {
		t.Errorf("ars order: %+v", ec)
	}
}

type fakeRefunds struct {
	orders  map[string]event.Event
	refunds map[string]map[string]float64
	calls   int
}

func (f *fakeRefunds) RefundTargets(_ context.Context, _, _ uint32, ids []string) (map[string]event.Event, map[string]map[string]float64, error) {
	f.calls++
	o := map[string]event.Event{}
	for _, id := range ids {
		if e, ok := f.orders[id]; ok {
			o[id] = e
		}
	}
	return o, f.refunds, nil
}

func TestBookRefunds(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	orderAt := time.Date(2026, 4, 3, 12, 0, 0, 0, time.UTC)
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	stored := func(id string, ec event.Ecommerce) event.Event {
		ec.OrderID = id
		return event.Event{OrgID: 9, SiteID: 1, Timestamp: orderAt, SessionID: 77, VisitorID: 5, Channel: "search", Country: "DE",
			URL: "https://shop.de/thanks", Path: "/thanks", Type: event.TypeOrder, Ecommerce: &ec}
	}
	store := &fakeRefunds{
		orders: map[string]event.Event{
			"A": stored("A", event.Ecommerce{Revenue: 100, Currency: "EUR"}),
			"U": stored("U", event.Ecommerce{Revenue: 80, Currency: "EUR", OriginalCurrency: "USD", OriginalRevenue: 100, FXRate: 0.8}),
		},
		refunds: map[string]map[string]float64{"A": {"R-old": 10}},
	}
	refund := func(order, rid, cur string, amount float64) event.Raw {
		r := raw(1, 999, t0, "https://shop.de/admin")
		r.OrgID, r.Type = 9, event.TypeRefund
		r.Ecommerce = &event.Ecommerce{OrderID: order, Revenue: amount, Currency: "EUR", OriginalCurrency: cur}
		if rid != "" {
			r.Props = map[string]string{event.PropRefundID: rid}
		}
		return r
	}
	pv := raw(1, 1, t0, "https://shop.de/")
	pv.Type = event.TypePageview
	batch := []event.Raw{
		pv,
		refund("A", "R-1", "", 30),    // partial, site currency
		refund("A", "R-1", "", 30),    // same refund id again in the batch: dropped
		refund("A", "R-old", "", 10),  // booked before: dropped
		refund("U", "", "USD", 50),    // in the order's currency: the order's rate
		refund("U", "G", "GBP", 8),    // another currency: the rate of the order's day
		refund("A", "full", "", 0),    // 0 = the whole order: what is left of it (100 - 10 - 30)
		refund("U", "big", "", 1e12),  // capped at what is left of the order (80 - 40 - 10)
		refund("A", "over", "", 5),    // the order is refunded in full: dropped
		refund("missing", "", "", 10), // no such order: dropped
	}
	w := &fakeWriter{}
	if err := handle(NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log).ConvertCurrencies(fakeRates{}).BookRefunds(store), batch); err != nil {
		t.Fatal(err)
	}
	var refunds []event.Event
	for _, e := range w.events {
		if e.Type == event.TypeRefund {
			refunds = append(refunds, e)
		}
	}
	if len(w.events) != 6 || len(refunds) != 5 || store.calls != 1 {
		t.Fatalf("events %d, refunds %d, lookups %d", len(w.events), len(refunds), store.calls)
	}
	want := []struct {
		rid         string
		revenue     float64
		origCur     string
		origRevenue float64
	}{{"R-1", -30, "", 0}, {"", -40, "USD", -50}, {"G", -10, "GBP", -8}, {"full", -60, "", 0}, {"big", -30, "", 0}}
	for i, r := range refunds {
		ec := r.Ecommerce
		if ec.Revenue != want[i].revenue || ec.OriginalCurrency != want[i].origCur || ec.OriginalRevenue != want[i].origRevenue ||
			r.Props[event.PropRefundID] != want[i].rid {
			t.Errorf("refund %d: %+v props %v", i, ec, r.Props)
		}
		// The order's time, visit and visitor: no new visit, the order's period and channel lose the revenue.
		if !r.Timestamp.Equal(orderAt) || r.SessionID != 77 || r.VisitorID != 5 || r.Channel != "search" || r.Country != "DE" ||
			r.URL != "https://shop.de/thanks" {
			t.Errorf("refund %d does not copy the order's visit: %+v", i, r)
		}
	}
	// The event id is derived from site, order and refund id: a resend has the same id.
	again, _ := (&Worker{fx: fakeRates{}}).refundRow(batch[1], store.orders["A"], "R-1")
	if again.EventID != refunds[0].EventID {
		t.Error("refund event id is not deterministic")
	}

	// Without a store refunds are dropped, the rest is written.
	w = &fakeWriter{}
	if err := handle(NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log), []event.Raw{pv, refund("A", "", "", 1)}); err != nil ||
		len(w.events) != 1 {
		t.Fatalf("without store: err %v, events %d", err, len(w.events))
	}
}
