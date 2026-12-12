package ingest

import (
	"context"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

// SiteLookup resolves a site in memory (e.g. *sites.Registry).
type SiteLookup interface {
	Lookup(ctx context.Context, id uint32) (sites.Site, bool)
}

var orgMismatchTotal = promauto.NewCounter(prometheus.CounterOpts{
	Name: "adnek_ingest_org_mismatch_total",
	Help: "Queued events dropped because their org_id is not the org of their site (forged queue messages).",
})

// VerifyOrgs makes the worker drop events whose org_id differs from their site's org, so a client that can publish
// to the queue cannot write into another tenant. Events of sites the registry does not know are kept (a site
// created moments ago; no org can read a site id it does not own).
func (w *Worker) VerifyOrgs(s SiteLookup) *Worker {
	w.sites = s
	return w
}

// verified returns batch without the events whose org does not match their site's (in place).
func (w *Worker) verified(ctx context.Context, batch []event.Raw) []event.Raw {
	if w.sites == nil {
		return batch
	}
	kept := batch[:0]
	for _, r := range batch {
		if s, ok := w.sites.Lookup(ctx, r.SiteID); ok && s.OrgID != r.OrgID {
			orgMismatchTotal.Inc()
			continue
		}
		kept = append(kept, r)
	}
	if n := len(batch) - len(kept); n > 0 {
		w.log.Warn("dropped events whose org does not own their site", "events", n)
	}
	return kept
}
