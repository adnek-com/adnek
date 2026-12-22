package collector

import (
	"net/http"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/event"
)

func TestOtherCurrencyAccepted(t *testing.T) {
	h := shopHarness(t)
	body := `{"site":5,"type":"order","url":"https://shop.de/thanks","order_id":"US-1","revenue":108.2,"tax":8.2,"currency":"USD",
		"items":[{"sku":"S","price":100}]}`
	if rec := h.do(http.MethodPost, body, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	// The worker converts: the collector keeps the amounts in the sent currency and marks it.
	o := h.pub.evs[0].Ecommerce
	if o.Currency != "EUR" || o.OriginalCurrency != "USD" || o.Revenue != 108.2 || o.Tax != 8.2 || o.Items[0].Price != 100 || o.FXRate != 0 {
		t.Fatalf("order: %+v", o)
	}
}

func TestCurrencyWithoutRate(t *testing.T) {
	h := shopHarness(t)
	rec := h.do(http.MethodPost, `{"site":5,"type":"order","url":"https://shop.de/","order_id":"a","revenue":1,"currency":"ARS"}`, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "no ECB reference rate") {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
}

func TestRefundAccepted(t *testing.T) {
	h := shopHarness(t)
	body := `[{"site":5,"type":"refund","url":"https://shop.de/","order_id":" A-1 ","revenue":5,"props":{"refund_id":"R-1"}},
		{"site":5,"type":"refund","url":"https://shop.de/","order_id":"A-2","currency":"GBP"}]`
	if rec := ingest(h, body, map[string]string{"Authorization": "Bearer " + testToken}); rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	r := h.pub.evs[0]
	if r.Type != event.TypeRefund || r.Ecommerce.OrderID != "A-1" || r.Ecommerce.Revenue != 5 || r.Props[event.PropRefundID] != "R-1" {
		t.Fatalf("refund: %+v %+v", r, r.Ecommerce)
	}
	if full := h.pub.evs[1].Ecommerce; full.Revenue != 0 || full.OriginalCurrency != "GBP" {
		t.Fatalf("full refund: %+v", full)
	}
}

func TestRefundInvalid(t *testing.T) {
	for name, body := range map[string]string{
		"without order id":   `{"site":5,"type":"refund","url":"https://shop.de/","revenue":1}`,
		"negative amount":    `{"site":5,"type":"refund","url":"https://shop.de/","order_id":"a","revenue":-1}`,
		"with items":         `{"site":5,"type":"refund","url":"https://shop.de/","order_id":"a","items":[{"sku":"s"}]}`,
		"refund id too long": `{"site":5,"type":"refund","url":"https://shop.de/","order_id":"a","props":{"refund_id":"` + strings.Repeat("r", 101) + `"}}`,
	} {
		h := shopHarness(t)
		if rec := ingest(h, body, map[string]string{"Authorization": "Bearer " + testToken}); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, rec.Code)
		}
	}
}

func TestSubscriptionEvents(t *testing.T) {
	h := shopHarness(t)
	body := `[{"site":5,"type":"event","name":"trial_started","url":"https://shop.de/","props":{"plan":"pro","interval":"year"}},
		{"site":5,"type":"event","name":"subscription_renewed","url":"https://shop.de/","props":{"plan":"pro","interval":"month","amount":"9.99","currency":"CHF"}},
		{"site":5,"type":"event","name":"trial_converted","url":"https://shop.de/","props":{"plan":"pro","amount":"99"}},
		{"site":5,"type":"event","name":"signup","url":"https://shop.de/","props":{"amount":"not checked"}}]`
	if rec := h.do(http.MethodPost, body, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	evs := h.pub.evs
	if evs[0].Ecommerce != nil || evs[3].Ecommerce != nil {
		t.Errorf("events without an amount carry no amount: %+v, %+v", evs[0].Ecommerce, evs[3].Ecommerce)
	}
	if ec := evs[1].Ecommerce; ec == nil || ec.Revenue != 9.99 || ec.Currency != "EUR" || ec.OriginalCurrency != "CHF" {
		t.Errorf("renewal: %+v", ec)
	}
	if ec := evs[2].Ecommerce; ec == nil || ec.Revenue != 99 || ec.Currency != "EUR" || ec.OriginalCurrency != "" {
		t.Errorf("conversion: %+v", ec)
	}

	for name, props := range map[string]string{
		"bad interval":          `{"interval":"monthly"}`,
		"bad amount":            `{"amount":"9,99"}`,
		"negative amount":       `{"amount":"-1"}`,
		"currency, no amount":   `{"currency":"USD"}`,
		"currency without rate": `{"amount":"1","currency":"ARS"}`,
	} {
		h := shopHarness(t)
		body := `{"site":5,"type":"event","name":"subscription_started","url":"https://shop.de/","props":` + props + `}`
		if rec := h.do(http.MethodPost, body, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, rec.Code)
		}
	}
}

func TestRefundNeedsToken(t *testing.T) { // ING-1: anonymous clients must not net orders to zero
	body := `{"site":5,"type":"refund","url":"https://shop.de/","order_id":"A-1","revenue":1e12,"props":{"refund_id":"x"}}`
	h := shopHarness(t)
	if rec := h.do(http.MethodPost, body, nil); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "ingest token") {
		t.Fatalf("/api/event: status %d: %s", rec.Code, rec.Body)
	}
	if rec := ingest(h, body, nil); rec.Code != http.StatusBadRequest || len(h.pub.evs) != 0 {
		t.Fatalf("v1 without token: status %d, published %d", rec.Code, len(h.pub.evs))
	}
}
