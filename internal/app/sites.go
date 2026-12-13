package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/collector"
	"github.com/adnek-com/adnek/internal/config"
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

// dropCounts is the source of getSiteDrops: the collector's counts when this process runs the collector or the
// collectors share them through Valkey; nil otherwise (an api pod would only see its own empty counts).
func dropCounts(cfg config.Config) api.DropsFunc {
	if cfg.HasRole(config.RoleCollector) || cfg.ValkeyURL != "" {
		return collector.RecentDrops
	}
	return nil
}

// hasUserIDKey reports whether the collector can keep user ids (a pseudonym key, or the secret key it falls back to).
func hasUserIDKey(cfg config.Config) bool {
	k, _ := cfg.PseudonymKeyBytes()
	return len(k) > 0
}
