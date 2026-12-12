package collector

// Ecommerce part of the wire format (docs/tracking/README.md "Ecommerce"): product_view
// carries one item, cart_update the cart's items and total, order the order id, totals and items. A pageview may
// carry one item (Matomo's product page view). Validation is strict: one bad value rejects the event.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

// Limits of the ecommerce fields.
const (
	maxItems    = 100
	maxOrderID  = 100
	maxSKU      = 100
	maxItemName = 200
	maxMoney    = 1e12 // per value; Decimal(18,4) holds up to 1e14
	maxQuantity = 1_000_000
)

// ecommerce validates the ecommerce fields of p for its type and returns them as event.Ecommerce (nil for
// types without ecommerce data, whose ecommerce fields are ignored). The currency defaults to the site's;
// another currency is rejected, so a site's sums never mix currencies.
func (p *payload) ecommerce(site sites.Site) (*event.Ecommerce, error) {
	switch p.Type {
	case event.TypeProductView, event.TypeCartUpdate, event.TypeOrder:
	case event.TypePageview:
		if len(p.Items) == 0 {
			return nil, nil
		}
		if len(p.Items) > 1 {
			return nil, errors.New("a pageview carries at most one product (items)")
		}
	default:
		return nil, nil
	}
	cur := site.Currency
	if p.Currency != "" {
		if !sites.ValidCurrency(p.Currency) {
			return nil, errors.New("currency must be an ISO 4217 code such as EUR")
		}
		if cur != "" && p.Currency != cur {
			return nil, fmt.Errorf("currency %s does not match the site currency %s", p.Currency, cur)
		}
		cur = p.Currency
	}
	ec := &event.Ecommerce{Currency: cur}
	switch p.Type {
	case event.TypeProductView:
		if len(p.Items) != 1 {
			return nil, errors.New("product_view needs exactly one item")
		}
	case event.TypeCartUpdate:
		ec.Revenue = p.Revenue
	case event.TypeOrder:
		id := strings.TrimSpace(p.OrderID)
		if id == "" || utf8.RuneCountInString(id) > maxOrderID {
			return nil, fmt.Errorf("order_id is required for type order (max %d characters)", maxOrderID)
		}
		ec.OrderID, ec.Revenue, ec.Subtotal, ec.Tax, ec.Shipping, ec.Discount = id, p.Revenue, p.Subtotal, p.Tax, p.Shipping, p.Discount
	}
	for name, v := range map[string]float64{"revenue": ec.Revenue, "subtotal": ec.Subtotal, "tax": ec.Tax, "shipping": ec.Shipping, "discount": ec.Discount} {
		if !money(v) {
			return nil, fmt.Errorf("%s must be between 0 and %g", name, maxMoney)
		}
	}
	if len(p.Items) > maxItems {
		return nil, fmt.Errorf("at most %d items", maxItems)
	}
	view := p.Type == event.TypeProductView || p.Type == event.TypePageview
	for i, it := range p.Items {
		it.SKU, it.Name, it.Category = strings.TrimSpace(it.SKU), strings.TrimSpace(it.Name), strings.TrimSpace(it.Category)
		switch {
		case it.SKU == "" || utf8.RuneCountInString(it.SKU) > maxSKU:
			return nil, fmt.Errorf("item %d: sku is required (max %d characters)", i, maxSKU)
		case utf8.RuneCountInString(it.Name) > maxItemName || utf8.RuneCountInString(it.Category) > maxItemName:
			return nil, fmt.Errorf("item %d: name and category must be at most %d characters", i, maxItemName)
		case !money(it.Price):
			return nil, fmt.Errorf("item %d: price must be between 0 and %g", i, maxMoney)
		case it.Quantity > maxQuantity:
			return nil, fmt.Errorf("item %d: quantity must be at most %d", i, maxQuantity)
		}
		if view {
			it.Quantity = 0 // a view has no quantity
		} else if it.Quantity == 0 {
			it.Quantity = 1
		}
		// ecommerce_items keys order lines by SKU: lines of one SKU merge (quantities add up, the price is
		// their average, so price × quantity keeps the line total).
		if j := slices.IndexFunc(ec.Items, func(x event.Item) bool { return x.SKU == it.SKU }); j >= 0 && !view {
			m := &ec.Items[j]
			q := m.Quantity + it.Quantity
			m.Price = (m.Price*float64(m.Quantity) + it.Price*float64(it.Quantity)) / float64(q)
			m.Quantity = min(q, maxQuantity)
			continue
		}
		ec.Items = append(ec.Items, it)
	}
	return ec, nil
}

// money reports whether v is a valid amount (JSON has no NaN or Inf; the Matomo mapping filters them).
func money(v float64) bool { return v >= 0 && v <= maxMoney }
