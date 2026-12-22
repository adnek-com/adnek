package collector

// Currencies, refunds and subscription events (docs/tracking/README.md "Ecommerce", docs/tracking/subscriptions.md).
// An amount in another currency than the site's is accepted when both have an ECB reference rate; the worker converts
// it with the rate of the event's day (ingest/currency.go) and keeps the original amount and currency.

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/fx"
	"github.com/adnek-com/adnek/internal/sites"
)

// currency checks the currency sent with an amount against the site's: cur is the currency the amount is stored in,
// orig the sent one when the worker must convert it ("" otherwise). A site without a currency stores what was sent.
func currency(sent, site string) (cur, orig string, err error) {
	if sent == "" || sent == site {
		return site, "", nil
	}
	if !sites.ValidCurrency(sent) {
		return "", "", errors.New("currency must be an ISO 4217 code such as EUR")
	}
	if site == "" {
		return sent, "", nil
	}
	for _, c := range []string{sent, site} {
		if !fx.Supported(c) {
			return "", "", fmt.Errorf("currency %s cannot be converted to the site currency %s: %s has no ECB reference rate; send amounts in %s",
				sent, site, c, site)
		}
	}
	return site, sent, nil
}

// refund validates a refund: the order id it refunds, an optional refund id (prop refund_id) and the refunded amount
// in revenue (0 = the order's whole revenue). It carries no items; whether the order exists is checked by the worker.
// Only a backend books refunds: without an ingest token anyone who guesses an order id could net it to zero.
func (p *payload) refund(ec *event.Ecommerce) error {
	if p.token == nil {
		return errors.New("type refund needs an ingest token (Authorization: Bearer adks_…)")
	}
	id := strings.TrimSpace(p.OrderID)
	if id == "" || utf8.RuneCountInString(id) > maxOrderID {
		return fmt.Errorf("order_id is required for type refund (max %d characters)", maxOrderID)
	}
	if rid := p.Props[event.PropRefundID]; utf8.RuneCountInString(rid) > maxOrderID || rid != strings.TrimSpace(rid) {
		return fmt.Errorf("prop %s must be at most %d characters without surrounding spaces", event.PropRefundID, maxOrderID)
	}
	if len(p.Items) > 0 {
		return errors.New("a refund carries no items")
	}
	ec.OrderID, ec.Revenue = id, p.Revenue
	return nil
}

// subscription returns the amount of a subscription event (props amount and currency) as an Ecommerce part, nil
// for other events and for subscription events without an amount (trials, cancellations).
func (p *payload) subscription(site sites.Site) (*event.Ecommerce, error) {
	if !slices.Contains(event.SubscriptionEvents, p.Name) {
		return nil, nil
	}
	if iv := p.Props[event.PropInterval]; iv != "" && !slices.Contains(intervals, iv) {
		return nil, fmt.Errorf("prop %s must be one of %s", event.PropInterval, strings.Join(intervals, ", "))
	}
	s := p.Props[event.PropAmount]
	if s == "" {
		if p.Props[event.PropCurrency] != "" {
			return nil, fmt.Errorf("prop %s needs prop %s", event.PropCurrency, event.PropAmount)
		}
		return nil, nil
	}
	amount, err := strconv.ParseFloat(s, 64)
	if err != nil || !money(amount) {
		return nil, fmt.Errorf("prop %s must be a number from 0 to %g, e.g. 9.99", event.PropAmount, maxMoney)
	}
	cur, orig, err := currency(p.Props[event.PropCurrency], site.Currency)
	if err != nil {
		return nil, fmt.Errorf("prop %s: %w", event.PropCurrency, err)
	}
	return &event.Ecommerce{Revenue: amount, Currency: cur, OriginalCurrency: orig}, nil
}

// intervals are the billing intervals of prop interval (semantic/subscriptions.go normalises them to a month).
var intervals = []string{"day", "week", "month", "quarter", "year"}
