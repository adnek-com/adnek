package app

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// bootstrapSiteLockKey is the Postgres advisory lock key of the headless first website ("adnekbst").
const bootstrapSiteLockKey int64 = 0x61646e656b627374

// bootstrapSite creates the first website from ADNEK_BOOTSTRAP_SITE_* (docs/install/gitops.md), so a GitOps install
// needs no exec: only while the instance has one organization (none: it creates one named ADNEK_ADMIN_ORG or
// "Default") and that organization has no website or app, also none in the trash. Replicas starting together queue on
// an advisory lock; the first creates the site, the others then find it. Reports whether it created one.
func bootstrapSite(ctx context.Context, cfg config.Config, pg *postgres.DB, w *audit.Writer, adminHosts []string, log *slog.Logger) (bool, error) {
	if cfg.BootstrapSiteDomain == "" {
		return false, nil
	}
	// Validate everything before the first write.
	s := sites.Site{Kind: sites.KindWebsite, Name: cmp.Or(strings.TrimSpace(cfg.BootstrapSiteName), cfg.BootstrapSiteDomain),
		Domain: cfg.BootstrapSiteDomain, Timezone: cfg.BootstrapSiteTimezone, Currency: cfg.BootstrapSiteCurrency,
		TrackingHost: cfg.BootstrapSiteTrackingHost}
	err := s.ApplyPreset("")
	if err == nil {
		err = s.Normalize()
	}
	if strings.TrimSpace(cfg.BootstrapSiteName) == "" {
		s.Name = s.Domain // normalised: no scheme, path or capitals
	}
	if err == nil && s.TrackingHost != "" && slices.Contains(adminHosts, s.TrackingHost) {
		err = fmt.Errorf("the tracking host %s is a host of this adnek instance; use one on the site's own domain", s.TrackingHost)
	}
	hosts := sites.DefaultPrivacy()
	hosts.AllowedHosts = cfg.BootstrapSiteAllowedHosts
	if err == nil {
		err = hosts.Validate() // normalises the list
	}
	if err != nil {
		return false, fmt.Errorf("ADNEK_BOOTSTRAP_SITE_*: %w", err)
	}

	created := false
	err = postgres.WithAdvisoryLock(ctx, cfg.PostgresURL, bootstrapSiteLockKey, func(ctx context.Context) error {
		orgs, err := pg.AuditOrgs(ctx)
		if err != nil {
			return err
		}
		var orgID uint32
		switch len(orgs) {
		case 0:
			o, err := pg.CreateOrg(ctx, cmp.Or(strings.TrimSpace(cfg.AdminOrg), "Default"))
			if err != nil {
				return err
			}
			orgID = o.ID
			w.Write(ctx, audit.Event{OrgID: orgID, ActorType: audit.ActorSystem, ActorLabel: "ADNEK_BOOTSTRAP_SITE_DOMAIN",
				Action: "org.created", TargetType: "org", TargetID: strconv.FormatUint(uint64(orgID), 10), Details: map[string]any{"name": o.Name}})
		case 1:
			orgID = orgs[0].ID
		default:
			log.Info("ADNEK_BOOTSTRAP_SITE_DOMAIN ignored: the instance has more than one organization")
			return nil
		}
		existing, err := pg.ListSitesByOrg(ctx, orgID)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(existing, func(e sites.Site) bool { return e.Kind != sites.KindGroup }) {
			return nil // applied before, or sites were added by hand
		}
		if trashed, err := pg.TrashedSites(ctx, orgID); err != nil || len(trashed) > 0 {
			return err
		}
		site, err := pg.AddSite(ctx, orgID, s)
		if err != nil {
			return fmt.Errorf("ADNEK_BOOTSTRAP_SITE_DOMAIN: %w", err)
		}
		if site.TrackingHost != "" { // the operator configured it: verified without a DNS TXT record (sites/hostproof.go)
			if err := pg.RecordHostProof(ctx, orgID, site.TrackingHost, true); err != nil {
				return fmt.Errorf("ADNEK_BOOTSTRAP_SITE_TRACKING_HOST: %w", err)
			}
			site.TrackingHostVerified = true
		}
		if len(hosts.AllowedHosts) > 0 {
			p, err := pg.GetPrivacy(ctx, orgID, site.ID)
			if err != nil {
				return err
			}
			p.AllowedHosts = hosts.AllowedHosts
			if _, err := pg.UpdatePrivacy(ctx, orgID, site.ID, p); err != nil {
				return fmt.Errorf("ADNEK_BOOTSTRAP_SITE_ALLOWED_HOSTS: %w", err)
			}
		}
		w.Write(ctx, audit.Event{OrgID: orgID, SiteID: site.ID, ActorType: audit.ActorSystem, ActorLabel: "ADNEK_BOOTSTRAP_SITE_DOMAIN",
			Action: "site.created", TargetType: "site", TargetID: strconv.FormatUint(uint64(site.ID), 10),
			Details: map[string]any{"name": site.Name, "domain": site.Domain, "tracking_host": site.TrackingHost, "allowed_hosts": hosts.AllowedHosts}})
		log.Info("first website created from ADNEK_BOOTSTRAP_SITE_DOMAIN", "org_id", orgID, "site_id", site.ID, "domain", site.Domain)
		created = true
		return nil
	})
	return created, err
}
