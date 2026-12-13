package ingest

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/adnek-com/adnek/internal/event"
)

// OrderStore tells which order ids of a site are already stored, and by which visitors (ClickHouse in production).
type OrderStore interface {
	KnownOrders(ctx context.Context, orgID, siteID uint32, ids []string) (map[string][]uint64, error)
}

// EventStore tells which event ids of a site are already stored in [from, to] (ClickHouse in production).
type EventStore interface {
	KnownEvents(ctx context.Context, orgID, siteID uint32, from, to time.Time, ids []uuid.UUID) (map[uuid.UUID]bool, error)
}

var (
	duplicateOrdersTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "adnek_ingest_duplicate_orders_total",
		Help: "Order events dropped because their visitor already sent the order id on the site (reloaded thank-you pages).",
	})
	redeliveredKnownTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "adnek_ingest_redelivered_known_total",
		Help: "Redelivered or resent (client event id) events dropped because an earlier delivery already wrote them (e.g. the ack was lost).",
	})
)

// DedupOrders makes the worker drop orders whose (site, order id, visitor) is already stored, is in a batch whose
// write is still running, or appears earlier in the batch: a reloaded thank-you page must not count an order twice.
// The visitor is part of the key because order ids come from unauthenticated hits: a key of (site, order id) alone
// let anyone claim upcoming order ids first and so suppress the real orders. A visitor whose id changed in between
// (cookieless ids rotate daily) counts a reload again.
// ponytail: ecommerce_items is keyed by (site, order id, sku), so the items of two visitors' orders with the same
// id collapse on merge (the events rows, and so revenue and order counts, stay apart); a visitor column in that
// sort key would need a table rebuild.
// ponytail: two workers handling the same order id in the same moment both write it; ecommerce_items collapses
// the items on merge, the events row stays. Route a site's events to one consumer if that ever matters.
func (w *Worker) DedupOrders(s OrderStore) *Worker {
	w.orders = s
	return w
}

// DedupRedeliveries makes the worker drop redelivered and resent events that are already stored. A batch is
// redelivered when its ack was lost or a later step failed after the INSERT succeeded; regrouped with other events it
// carries another insert deduplication token, so without this check its events would be written twice (and the
// sessions table, the visits and the daily rollups would keep the duplicates). An event with a client event id
// (event.Raw.ClientEID) is resent by its SDK when a request timed out; past the queue's duplicate window it arrives as
// a new message with the same id. Only these two kinds pay for the lookup.
// ponytail: two copies of a client event in batches handled at the same moment are both written (neither is stored
// yet); track pending ids like newOrders if SDK retries ever race their first attempt.
func (w *Worker) DedupRedeliveries(s EventStore) *Worker {
	w.known = s
	return w
}

// site keys per-site lookups.
type site struct{ org, id uint32 }

// resendSlack widens the lookup of a client event: a resend's clock correction (sent) may round to the next minute.
const resendSlack = time.Minute

// unwritten returns batch without redelivered or resent events that are already stored (in place).
func (w *Worker) unwritten(ctx context.Context, batch []event.Raw) ([]event.Raw, error) {
	if w.known == nil {
		return batch, nil
	}
	type span struct {
		from, to time.Time
		ids      []uuid.UUID
	}
	spans := map[site]*span{}
	for _, r := range batch {
		if !r.Redelivered && !r.ClientEID {
			continue
		}
		from, to := r.Timestamp, r.Timestamp
		if r.ClientEID {
			from, to = from.Add(-resendSlack), to.Add(resendSlack)
		}
		k := site{r.OrgID, r.SiteID}
		s := spans[k]
		if s == nil {
			s = &span{from: from, to: to}
			spans[k] = s
		}
		s.from, s.to = minTime(s.from, from), maxTime(s.to, to)
		s.ids = append(s.ids, r.EventID)
	}
	if len(spans) == 0 {
		return batch, nil
	}
	known := map[uuid.UUID]bool{}
	for k, s := range spans {
		m, err := w.known.KnownEvents(ctx, k.org, k.id, s.from, s.to, s.ids)
		if err != nil {
			return nil, fmt.Errorf("look up redelivered events: %w", err)
		}
		for id := range m {
			known[id] = true
		}
	}
	kept := batch[:0]
	for _, r := range batch {
		if (r.Redelivered || r.ClientEID) && known[r.EventID] {
			redeliveredKnownTotal.Inc()
			continue
		}
		kept = append(kept, r)
	}
	return kept, nil
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// orderKey is an order of a site, as sent by one visitor.
type orderKey struct {
	site
	id      string
	visitor uint64
}

// newOrders returns batch without re-sent orders (in place) and the orders it kept, which count as pending until
// release(kept): queue.Consume handles batch N+1 while batch N is still being written, so an order re-sent within
// that moment is neither stored nor in its own batch yet. An error fails the batch (the queue redelivers it).
func (w *Worker) newOrders(ctx context.Context, batch []event.Raw) ([]event.Raw, []orderKey, error) {
	if w.orders == nil {
		return batch, nil, nil
	}
	ids := map[site][]string{}
	for _, r := range batch {
		if r.Type == event.TypeOrder && r.Ecommerce != nil {
			k := site{r.OrgID, r.SiteID}
			ids[k] = append(ids[k], r.Ecommerce.OrderID)
		}
	}
	if len(ids) == 0 {
		return batch, nil, nil
	}
	known := map[orderKey]bool{}
	for k, list := range ids {
		m, err := w.orders.KnownOrders(ctx, k.org, k.id, list)
		if err != nil {
			return nil, nil, fmt.Errorf("look up orders: %w", err)
		}
		for id, vids := range m {
			for _, v := range vids {
				known[orderKey{k, id, v}] = true
			}
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	kept := batch[:0]
	var added []orderKey
	for _, r := range batch {
		if r.Type == event.TypeOrder && r.Ecommerce != nil {
			k := orderKey{site{r.OrgID, r.SiteID}, r.Ecommerce.OrderID, r.VisitorID}
			if known[k] || w.pending[k] {
				duplicateOrdersTotal.Inc()
				continue
			}
			known[k] = true // a second copy in the same batch
			if w.pending == nil {
				w.pending = map[orderKey]bool{}
			}
			w.pending[k] = true
			added = append(added, k)
		}
		kept = append(kept, r)
	}
	return kept, added, nil
}

// release ends the pending state of orders once their batch is written (they are stored now) or failed (the queue
// redelivers them).
func (w *Worker) release(orders []orderKey) {
	if len(orders) == 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, k := range orders {
		delete(w.pending, k)
	}
}
