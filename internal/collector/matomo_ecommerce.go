package collector

// Matomo ecommerce parameters (tracking HTTP API concepts; no Matomo code): idgoal=0 with ec_id is an order,
// without it a cart update; revenue is the grand total (cart total), ec_st/ec_tx/ec_sh/ec_dt the subtotal, tax,
// shipping and discount; ec_items the items as [[sku, name, category, price, quantity], …]. A pageview with
// _pks/_pkn/_pkc/_pkp (setEcommerceView) is also a product view. Matomo truncates instead of rejecting, so the
// mapping cuts long values and keeps the first 100 items; amounts still go through the strict validation.

import (
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/adnek-com/adnek/internal/clip"
	"github.com/adnek-com/adnek/internal/event"
)

// matomoCart maps an idgoal=0 request onto p (order with ec_id, cart update without).
func matomoCart(q url.Values, p *payload) {
	p.Type, p.Revenue, p.Items = event.TypeCartUpdate, number(q.Get("revenue")), matomoItems(q.Get("ec_items"))
	if id := q.Get("ec_id"); id != "" {
		p.Type, p.OrderID = event.TypeOrder, clip.Runes(id, maxOrderID)
		p.Subtotal, p.Tax, p.Shipping, p.Discount = number(q.Get("ec_st")), number(q.Get("ec_tx")), number(q.Get("ec_sh")), number(q.Get("ec_dt"))
	}
}

// matomoProductView attaches the product of setEcommerceView to a pageview. Category pages (no _pks) are not
// product views. ponytail: Matomo's category page views are dropped; add a kind "category_view" if needed.
func matomoProductView(q url.Values, p *payload) {
	if sku := q.Get("_pks"); sku != "" {
		p.Items = []event.Item{matomoItem(sku, q.Get("_pkn"), q.Get("_pkc"), q.Get("_pkp"), "")}
	}
}

// matomoItems parses ec_items; malformed JSON or entries without a SKU are skipped (Matomo ignores them too).
func matomoItems(s string) []event.Item {
	var raw [][]any
	if json.Unmarshal([]byte(s), &raw) != nil {
		return nil
	}
	var items []event.Item
	for _, r := range raw {
		f := func(i int) string {
			if i >= len(r) || r[i] == nil {
				return ""
			}
			switch v := r[i].(type) {
			case string:
				return v
			case float64:
				return strconv.FormatFloat(v, 'f', -1, 64)
			default: // category as an array
				b, _ := json.Marshal(v)
				return string(b)
			}
		}
		if f(0) == "" || len(items) == maxItems {
			continue
		}
		items = append(items, matomoItem(f(0), f(1), f(2), f(3), f(4)))
	}
	return items
}

// matomoItem builds an item; category may be a JSON array of up to five categories, of which the first is kept.
// An invalid quantity becomes 1, an invalid price 0.
func matomoItem(sku, name, category, price, quantity string) event.Item {
	if strings.HasPrefix(category, "[") {
		var cats []string
		_ = json.Unmarshal([]byte(category), &cats)
		category = ""
		for _, c := range cats {
			if c = strings.TrimSpace(c); c != "" {
				category = c
				break
			}
		}
	}
	qty := uint32(1)
	if n := number(quantity); n >= 1 && n <= maxQuantity {
		qty = uint32(math.Round(n))
	}
	return event.Item{SKU: clip.Runes(sku, maxSKU), Name: clip.Runes(name, maxItemName), Category: clip.Runes(category, maxItemName),
		Price: number(price), Quantity: qty}
}
