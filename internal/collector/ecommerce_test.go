package collector

import (
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// shopHarness is newHarness with site 5, a EUR shop on shop.de.
func shopHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{mux: http.NewServeMux(), pub: &fakePub{}, salts: &fakeSalts{}, now: time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)}
	New(Options{
		Sites:       fakeSites{5: {ID: 5, OrgID: 9, Domain: "shop.de", Currency: "EUR"}},
		Credentials: &fakeCreds{used: map[[2]int64]int{}, toks: map[string]sites.IngestToken{iam.HashToken(testToken): {ID: 7, OrgID: 9, Sites: []uint32{5}}}},
		Salts:       h.salts,
		Publisher:   h.pub,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:         func() time.Time { return h.now },
	}).Routes(h.mux)
	return h
}

func TestEcommerceAccepted(t *testing.T) {
	h := shopHarness(t)
	body := `[{"site":5,"type":"product_view","url":"https://shop.de/p/1","items":[{"sku":" SKU-1 ","name":"Mug","category":"Kitchen","price":12.5,"quantity":3}]},
		{"site":5,"type":"cart_update","url":"https://shop.de/cart","revenue":25,"items":[{"sku":"SKU-1","price":12.5,"quantity":2}]},
		{"site":5,"type":"order","url":"https://shop.de/thanks","order_id":"A-1","revenue":30.9,"subtotal":25,"tax":4.9,"shipping":3,"discount":2,"currency":"EUR",
		 "items":[{"sku":"SKU-1","name":"Mug","price":12.5,"quantity":2}]},
		{"site":5,"type":"pageview","url":"https://shop.de/","order_id":"ignored","revenue":5}]`
	if rec := h.do(http.MethodPost, body, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	evs := h.pub.evs
	if len(evs) != 4 {
		t.Fatalf("published %d, want 4", len(evs))
	}
	view := evs[0].Ecommerce
	if view == nil || len(view.Items) != 1 || view.Items[0] != (event.Item{SKU: "SKU-1", Name: "Mug", Category: "Kitchen", Price: 12.5}) ||
		view.Currency != "EUR" {
		t.Errorf("product view: %+v", view)
	}
	if cart := evs[1].Ecommerce; cart == nil || cart.Revenue != 25 || cart.OrderID != "" || cart.Items[0].Quantity != 2 {
		t.Errorf("cart: %+v", cart)
	}
	o := evs[2].Ecommerce
	if o == nil || o.OrderID != "A-1" || o.Revenue != 30.9 || o.Subtotal != 25 || o.Tax != 4.9 || o.Shipping != 3 || o.Discount != 2 ||
		o.Currency != "EUR" || len(o.Items) != 1 || o.Items[0].Quantity != 2 {
		t.Errorf("order: %+v", o)
	}
	if evs[3].Ecommerce != nil {
		t.Errorf("pageview without items must carry no ecommerce part: %+v", evs[3].Ecommerce)
	}
}

func TestEcommerceDefaults(t *testing.T) {
	h := shopHarness(t)
	body := `{"site":5,"type":"order","url":"https://shop.de/thanks","order_id":"B","revenue":10,"items":[{"sku":"S","price":10}]}`
	if rec := h.do(http.MethodPost, body, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	o := h.pub.evs[0].Ecommerce
	if o.Currency != "EUR" || o.Items[0].Quantity != 1 {
		t.Errorf("want site currency and quantity 1, got %+v", o)
	}
}

func TestEcommerceInvalid(t *testing.T) {
	item := func(s string) string { return `"items":[` + s + `]` }
	many := strings.TrimSuffix(strings.Repeat(`{"sku":"s"},`, 101), ",")
	for _, tc := range []struct{ name, body string }{
		{"order without id", `{"site":5,"type":"order","url":"https://shop.de/","revenue":1}`},
		{"order id too long", `{"site":5,"type":"order","url":"https://shop.de/","order_id":"` + strings.Repeat("x", 101) + `"}`},
		{"negative revenue", `{"site":5,"type":"order","url":"https://shop.de/","order_id":"a","revenue":-1}`},
		{"huge tax", `{"site":5,"type":"order","url":"https://shop.de/","order_id":"a","tax":1e13}`},
		{"currency without a reference rate", `{"site":5,"type":"order","url":"https://shop.de/","order_id":"a","currency":"ARS"}`},
		{"unknown currency", `{"site":5,"type":"order","url":"https://shop.de/","order_id":"a","currency":"EURO"}`},
		{"lower-case currency", `{"site":5,"type":"order","url":"https://shop.de/","order_id":"a","currency":"eur"}`},
		{"too many items", `{"site":5,"type":"cart_update","url":"https://shop.de/",` + item(many) + `}`},
		{"item without sku", `{"site":5,"type":"cart_update","url":"https://shop.de/",` + item(`{"name":"x"}`) + `}`},
		{"sku too long", `{"site":5,"type":"cart_update","url":"https://shop.de/",` + item(`{"sku":"`+strings.Repeat("s", 101)+`"}`) + `}`},
		{"name too long", `{"site":5,"type":"cart_update","url":"https://shop.de/",` + item(`{"sku":"s","name":"`+strings.Repeat("n", 201)+`"}`) + `}`},
		{"negative price", `{"site":5,"type":"cart_update","url":"https://shop.de/",` + item(`{"sku":"s","price":-2}`) + `}`},
		{"fractional quantity", `{"site":5,"type":"cart_update","url":"https://shop.de/",` + item(`{"sku":"s","quantity":1.5}`) + `}`},
		{"negative quantity", `{"site":5,"type":"cart_update","url":"https://shop.de/",` + item(`{"sku":"s","quantity":-1}`) + `}`},
		{"huge quantity", `{"site":5,"type":"cart_update","url":"https://shop.de/",` + item(`{"sku":"s","quantity":1000001}`) + `}`},
		{"view without item", `{"site":5,"type":"product_view","url":"https://shop.de/"}`},
		{"view with two items", `{"site":5,"type":"product_view","url":"https://shop.de/",` + item(`{"sku":"a"},{"sku":"b"}`) + `}`},
		{"pageview with two items", `{"site":5,"type":"pageview","url":"https://shop.de/",` + item(`{"sku":"a"},{"sku":"b"}`) + `}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := shopHarness(t)
			if rec := h.do(http.MethodPost, tc.body, nil); rec.Code != http.StatusBadRequest {
				t.Fatalf("status %d, want 400 (%s)", rec.Code, rec.Body)
			}
			if len(h.pub.evs) != 0 {
				t.Error("published an invalid event")
			}
		})
	}
}

func TestEcommerceMergesSKULines(t *testing.T) {
	p := payload{WireEvent: event.WireEvent{Type: event.TypeOrder, OrderID: "x", Items: []event.Item{{SKU: "a", Price: 10, Quantity: 1},
		{SKU: "b", Price: 1}, {SKU: "a", Price: 20, Quantity: 3}}}}
	ec, err := p.ecommerce(sites.Site{Currency: "EUR"})
	if err != nil || len(ec.Items) != 2 || ec.Items[0].Quantity != 4 || ec.Items[0].Price != 17.5 {
		t.Fatalf("got %+v, %v", ec, err)
	}
}

func TestEcommerceSiteWithoutCurrency(t *testing.T) {
	p := payload{WireEvent: event.WireEvent{Type: event.TypeOrder, OrderID: "x", Currency: "CHF"}}
	ec, err := p.ecommerce(sites.Site{})
	if err != nil || ec.Currency != "CHF" {
		t.Fatalf("got %+v, %v", ec, err)
	}
}
