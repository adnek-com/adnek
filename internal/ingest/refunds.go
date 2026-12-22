package ingest

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/fx"
)

// RefundStore finds the stored orders that refunds refer to (ClickHouse in production): per order id the first
// stored order row, and the refund ids already booked against it with their amounts (positive, site currency).
type RefundStore interface {
	RefundTargets(ctx context.Context, orgID, siteID uint32, orderIDs []string) (map[string]event.Event, map[string]map[string]float64, error)
}

var refundsDroppedTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "adnek_ingest_refunds_dropped_total",
	Help: "Refunds not booked by reason: unknown_order (no stored order with the id on the site), duplicate (the refund id was booked), refunded (the order is refunded in full), rate (no exchange rate).",
}, []string{"reason"})

// refundNamespace derives the event id of a refund from its site, order id and refund id, so a re-sent refund that
// slips past the lookup (sent twice within one batch write) has the same sorting key and collapses on merge.
var refundNamespace = uuid.MustParse("6b1f9c1e-5d0a-4c55-9f1e-2d7c3a1b8e40")

// halfCent is half the stored money precision (Decimal(18,4)): float sums of refunds within it count as equal.
const halfCent = 0.00005

// BookRefunds makes the worker book refunds against their stored orders; without it refunds are dropped.
func (w *Worker) BookRefunds(s RefundStore) *Worker {
	w.refundStore = s
	return w
}

// refunds removes the refunds from batch (in place) and returns them as rows ready to write: a copy of the refunded
// order's row (its time, visit, visitor and visit-level fields, so the visit and its period lose the revenue, and no
// visit or visitor is added) with type refund, the refund id as prop and the refunded amount as negative revenue in
// the site currency. A refund without a stored order, or with a refund id already booked for the order (one refund
// per order without an id), is dropped.
// ponytail: an order written in the same batch as its refund is not found yet (the refund is dropped); servers send
// refunds long after the order, so the batch is not searched.
func (w *Worker) refunds(ctx context.Context, batch []event.Raw) ([]event.Raw, []event.Event, error) {
	ids := map[site]map[string]bool{}
	for _, r := range batch {
		if r.Type == event.TypeRefund && r.Ecommerce != nil {
			k := site{r.OrgID, r.SiteID}
			if ids[k] == nil {
				ids[k] = map[string]bool{}
			}
			ids[k][r.Ecommerce.OrderID] = true
		}
	}
	if len(ids) == 0 {
		return batch, nil, nil
	}
	type target struct {
		order  event.Event
		booked map[string]bool
		left   float64 // the order's revenue not refunded yet (site currency)
	}
	targets := map[site]map[string]*target{}
	for k, set := range ids {
		targets[k] = map[string]*target{}
		if w.refundStore == nil {
			continue
		}
		orders, refunds, err := w.refundStore.RefundTargets(ctx, k.org, k.id, slices.Sorted(maps.Keys(set)))
		if err != nil {
			return nil, nil, fmt.Errorf("look up refunded orders: %w", err)
		}
		for id, o := range orders {
			t := &target{order: o, booked: map[string]bool{}}
			if o.Ecommerce != nil {
				t.left = o.Ecommerce.Revenue
			}
			for rid, amount := range refunds[id] {
				t.booked[rid] = true
				t.left -= amount
			}
			targets[k][id] = t
		}
	}
	var out []event.Event
	kept := batch[:0]
	for _, r := range batch {
		if r.Type != event.TypeRefund {
			kept = append(kept, r)
			continue
		}
		if r.Ecommerce == nil {
			continue
		}
		rid := r.Props[event.PropRefundID]
		t := targets[site{r.OrgID, r.SiteID}][r.Ecommerce.OrderID]
		switch {
		case t == nil || t.order.Ecommerce == nil:
			refundsDroppedTotal.WithLabelValues("unknown_order").Inc()
			continue
		case t.booked[rid]:
			refundsDroppedTotal.WithLabelValues("duplicate").Inc()
			continue
		}
		ev, ok := w.refundRow(r, t.order, rid)
		if !ok {
			refundsDroppedTotal.WithLabelValues("rate").Inc()
			continue
		}
		// Never more than the order's revenue not refunded yet: a larger refund (or a whole-order refund after partial
		// ones) books the rest, a refund of a fully refunded order is dropped.
		if ec := ev.Ecommerce; -ec.Revenue > t.left+halfCent {
			if t.left < halfCent {
				refundsDroppedTotal.WithLabelValues("refunded").Inc()
				continue
			}
			ec.OriginalRevenue *= t.left / -ec.Revenue
			ec.Revenue = -t.left
		}
		t.left += ev.Ecommerce.Revenue
		t.booked[rid] = true
		out = append(out, ev)
	}
	return kept, out, nil
}

// refundRow builds the row of refund r against order o. The amount is converted with the order's own rate when it
// is in the order's original currency (a full refund nets the order to exactly 0), else with the rate of the order's
// day; an amount of 0 refunds the order's whole revenue.
func (w *Worker) refundRow(r event.Raw, o event.Event, rid string) (event.Event, bool) {
	oc, rc := o.Ecommerce, r.Ecommerce
	site := oc.Currency
	cur := cmp.Or(rc.OriginalCurrency, rc.Currency, site)
	ec := &event.Ecommerce{OrderID: oc.OrderID, Currency: site}
	switch {
	case rc.Revenue == 0: // the whole order
		ec.Revenue, ec.OriginalCurrency, ec.OriginalRevenue, ec.FXRate = oc.Revenue, oc.OriginalCurrency, oc.OriginalRevenue, oc.FXRate
	case cur == site:
		ec.Revenue = rc.Revenue
	default:
		rate := oc.FXRate
		if cur != oc.OriginalCurrency || rate == 0 {
			var ok bool
			if w.fx == nil {
				return event.Event{}, false
			}
			if rate, ok = w.fx.Rate(cur, site, o.Timestamp); !ok {
				return event.Event{}, false
			}
		}
		ec.Revenue, ec.OriginalCurrency, ec.OriginalRevenue, ec.FXRate = fx.Convert(rc.Revenue, rate), cur, rc.Revenue, rate
	}
	ec.Revenue, ec.OriginalRevenue = -ec.Revenue, -ec.OriginalRevenue
	ev := o
	ev.EventID = uuid.NewSHA1(refundNamespace, fmt.Appendf(nil, "%d\x00%d\x00%s\x00%s", r.OrgID, r.SiteID, oc.OrderID, rid))
	ev.Type, ev.Name, ev.Value, ev.DurationMS = event.TypeRefund, "", 0, 0
	ev.Props = nil
	if rid != "" {
		ev.Props = map[string]string{event.PropRefundID: rid}
	}
	ev.Ecommerce, ev.Stack = ec, ""
	return ev, true
}
