package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

// refreshSites reloads this process's collector registry after a site write, so a deleted site's events are
// rejected at once (new sites are also found by the registry's on-demand lookup). nil without a collector
// role here; collectors in other pods pick changes up within ADNEK_SITE_REFRESH_INTERVAL.
func refreshSites(reg *sites.Registry, log *slog.Logger) func() {
	if reg == nil {
		return nil
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := reg.Refresh(ctx); err != nil {
			log.Warn("site registry refresh after site write failed", "err", err)
		}
	}
}
