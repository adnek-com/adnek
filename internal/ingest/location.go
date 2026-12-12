package ingest

import (
	"context"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

// limitLocation drops the location below the site's location_detail (compliance presets, docs/privacy-and-compliance.md)
// before the session stamps it on the visit. Sites the registry does not know keep the default (city).
func (w *Worker) limitLocation(ctx context.Context, ev *event.Event) {
	if w.sites == nil {
		return
	}
	s, ok := w.sites.Lookup(ctx, ev.SiteID)
	if !ok {
		return
	}
	switch s.PrivacySettings().LocationDetail {
	case sites.LocationCountry:
		ev.Region, ev.City = "", ""
	case sites.LocationRegion:
		ev.City = ""
	}
}
