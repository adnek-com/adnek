package retention

import (
	"context"
	"strconv"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/clip"
	"github.com/adnek-com/adnek/internal/sites"
)

// DeletionQueue is the Postgres queue of deleted sites (pending_site_deletions, filled by a trigger on sites in the
// deleting transaction, so no deletion path can skip it).
type DeletionQueue interface {
	PendingSiteDeletions(ctx context.Context) ([]sites.Site, error)
	// FinishSiteDeletion removes the entry (failure "") or records the failed attempt.
	FinishSiteDeletion(ctx context.Context, site sites.Site, failure string) error
	// QueueOrphanSites queues the sites (OrgID, ID) whose id was handed out by Postgres but no longer exists; it returns
	// how many it queued. Ids Postgres never allocated (foreign or synthetic data) are left alone.
	QueueOrphanSites(ctx context.Context, refs []sites.Site) (int, error)
	// PurgeTrashedSites deletes the sites in the trash since before cutoff (their deletion queues them here) and
	// returns them.
	PurgeTrashedSites(ctx context.Context, cutoff time.Time) ([]sites.Site, error)
}

// SitePurger deletes a site's events, visits, ecommerce items and roll-ups and lists the sites ClickHouse has rows
// of.
type SitePurger interface {
	DeleteSiteEvents(ctx context.Context, orgID, siteID uint32) error
	EventSites(ctx context.Context) ([]sites.Site, error)
}

// sweepEvery is how often the orphan sweep compares ClickHouse's sites with Postgres.
const sweepEvery = 24 * time.Hour

// purgeDeleted deletes the ClickHouse rows of deleted sites (SEC-06): the API's immediate delete can be lost to a
// crash, restart or timeout, and retention iterates Postgres sites only, so without this queue those rows would
// outlive every retention promise. Once a day it also queues sites that have rows but no Postgres row (deleted
// before the queue existed). Failures stay queued and retry on the next run.
func (j *Job) purgeDeleted(ctx context.Context, now time.Time) {
	if j.Deletions == nil || j.Purger == nil {
		return
	}
	if now.Sub(j.lastSweep) >= sweepEvery {
		refs, err := j.Purger.EventSites(ctx)
		if err == nil {
			var n int
			if n, err = j.Deletions.QueueOrphanSites(ctx, refs); n > 0 {
				j.log().Warn("orphaned site rows queued for deletion", "sites", n)
			}
		}
		if err != nil {
			j.log().Error("orphan site sweep failed", "err", err)
		} else {
			j.lastSweep = now
		}
	}
	// Sites in the trash for longer than sites.TrashRetention are deleted for good (audited as the system's
	// site.deleted); their rows follow below.
	if gone, err := j.Deletions.PurgeTrashedSites(ctx, now.Add(-sites.TrashRetention)); err != nil {
		j.log().Error("purge trashed sites", "err", err)
	} else {
		for _, s := range gone {
			j.log().Info("trashed site deleted for good", "org", s.OrgID, "site", s.ID)
			j.Audit.Write(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, ActorType: audit.ActorSystem, ActorLabel: "retention",
				Action: "site.deleted", TargetType: "site", TargetID: strconv.FormatUint(uint64(s.ID), 10),
				Details: map[string]any{"name": s.Name, "via": "trash", "trashed_days": int(sites.TrashRetention.Hours() / 24)}})
		}
	}
	pending, err := j.Deletions.PendingSiteDeletions(ctx)
	if err != nil {
		j.log().Error("pending site deletions", "err", err)
		return
	}
	for _, ref := range pending {
		failure := ""
		if err := j.Purger.DeleteSiteEvents(ctx, ref.OrgID, ref.ID); err != nil {
			failure = clip.Bytes(err.Error(), 500) // whole characters: Postgres rejects invalid UTF-8
			j.log().Error("deleted site purge failed", "org", ref.OrgID, "site", ref.ID, "err", err)
		} else {
			j.log().Info("deleted site purged", "org", ref.OrgID, "site", ref.ID)
		}
		if err := j.Deletions.FinishSiteDeletion(ctx, ref, failure); err != nil {
			j.log().Error("site deletion queue", "org", ref.OrgID, "site", ref.ID, "err", err)
		}
	}
}
