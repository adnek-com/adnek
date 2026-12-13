package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/collector"
	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres"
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

// ingestCredentials loads the collector's publishable keys and ingest tokens with every registry refresh, and stores
// last_used_at of those the collector accepted with every periodic one (never on a request). Only the collector role
// needs them.
// ponytail: a failed last_used_at update is logged and that interval's usage forgotten; "last used" is a hint.
func ingestCredentials(pg *postgres.DB, svc *iam.Service, log *slog.Logger) (sites.CredentialLoader, sites.UsageRecorder) {
	record := func(ctx context.Context, used sites.Usage) {
		ctx = authz.System(ctx)
		if err := pg.TouchSiteKeys(ctx, used.Keys); err != nil {
			log.Warn("site keys: last used not stored", "err", err)
		}
		if err := svc.TouchTokens(ctx, used.Tokens); err != nil {
			log.Warn("ingest tokens: last used not stored", "err", err)
		}
	}
	return func(ctx context.Context, list []sites.Site) (sites.Credentials, error) {
		ctx = authz.System(ctx) // every org's credentials by design, like the sites themselves
		keys, err := pg.ActiveSiteKeys(ctx)
		if err != nil {
			return sites.Credentials{}, err
		}
		byOrg := map[uint32][]uint32{}
		for _, s := range list {
			if s.Kind != sites.KindGroup {
				byOrg[s.OrgID] = append(byOrg[s.OrgID], s.ID)
			}
		}
		grants, err := svc.IngestTokens(ctx, byOrg)
		if err != nil {
			return sites.Credentials{}, err
		}
		toks := make(map[string]sites.IngestToken, len(grants))
		for _, g := range grants {
			toks[g.Hash] = sites.IngestToken{ID: g.ID, OrgID: g.OrgID, Sites: g.SiteIDs}
		}
		return sites.Credentials{Keys: keys, Tokens: toks}, nil
	}, record
}
