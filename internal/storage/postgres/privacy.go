package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// ListSitesWithPrivacy returns all sites with their privacy settings (the collector's site registry).
func (db *DB) ListSitesWithPrivacy(ctx context.Context) ([]sites.Site, error) {
	list, err := db.ListSites(ctx)
	if err != nil {
		return nil, err
	}
	// Read after the sites, so every listed site has a row here (sites are never renumbered).
	rows, err := db.q.ListSitePrivacy(ctx)
	if err != nil {
		return nil, fmt.Errorf("list site privacy: %w", err)
	}
	byID := make(map[uint32]sites.Privacy, len(rows))
	search := make(map[uint32]string, len(rows)) // site search parameters
	for _, r := range rows {
		p := privacy(r.RetentionMonths, r.RespectDnt, r.StoreIpNone, r.ExcludedIps,
			r.ExcludedUserAgents, r.ExcludedQueryParams, r.AllowedHosts, nil)
		p.ConsentMode, p.LocationDetail = r.ConsentMode, r.LocationDetail
		p.CrossDomain, p.UserIDEnabled = r.CrossDomainLinking, r.UserIDEnabled
		p.ReferralExclusions, p.URLRules = nonNil(r.ReferralExclusions), urlRules(r.UrlRules)
		p.AcceptWithoutKey = r.AcceptWithoutKey
		p.RecordingSampleRate, p.RecordingUnmaskText = int(r.RecordingSampleRate), r.RecordingUnmaskText
		byID[uint32(r.ID)] = p
		search[uint32(r.ID)] = strings.Join(r.SearchParams, ",")
	}
	for i := range list {
		p, ok := byID[list[i].ID]
		if !ok {
			p = sites.DefaultPrivacy()
		}
		list[i].Privacy = &p
		list[i].SearchParams = search[list[i].ID]
	}
	return list, nil
}

// GetPrivacy returns the privacy settings of a site of org orgID, or sites.ErrSiteNotFound.
func (db *DB) GetPrivacy(ctx context.Context, orgID, siteID uint32) (sites.Privacy, error) {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return sites.Privacy{}, sites.ErrSiteNotFound
	}
	r, err := db.q.GetSitePrivacy(ctx, pgdb.GetSitePrivacyParams{OrgID: oid, ID: sid})
	if errors.Is(err, pgx.ErrNoRows) {
		return sites.Privacy{}, sites.ErrSiteNotFound
	}
	if err != nil {
		return sites.Privacy{}, fmt.Errorf("get site privacy: %w", err)
	}
	p := privacy(r.RetentionMonths, r.RespectDnt, r.StoreIpNone, r.ExcludedIps, r.ExcludedUserAgents,
		r.ExcludedQueryParams, r.AllowedHosts, r.RetentionRanAt)
	p.ConsentMode, p.LocationDetail = r.ConsentMode, r.LocationDetail
	p.CrossDomain, p.UserIDEnabled = r.CrossDomainLinking, r.UserIDEnabled
	p.ReferralExclusions, p.URLRules = nonNil(r.ReferralExclusions), urlRules(r.UrlRules)
	p.AcceptWithoutKey = r.AcceptWithoutKey
	p.RecordingSampleRate, p.RecordingUnmaskText = int(r.RecordingSampleRate), r.RecordingUnmaskText
	return p, nil
}

// UpdatePrivacy validates p and stores it for a site of org orgID. Errors: sites.ErrSiteNotFound,
// sites.ErrInvalidPrivacy.
func (db *DB) UpdatePrivacy(ctx context.Context, orgID, siteID uint32, p sites.Privacy) (sites.Privacy, error) {
	if err := p.Validate(); err != nil {
		return sites.Privacy{}, err
	}
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return sites.Privacy{}, sites.ErrSiteNotFound
	}
	rules, err := json.Marshal(p.URLRules)
	if err != nil {
		return sites.Privacy{}, fmt.Errorf("update site privacy: %w", err)
	}
	nets := make([]netip.Prefix, len(p.ExcludedIPs))
	for i, s := range p.ExcludedIPs {
		if nets[i], err = sites.ParseIPRange(s); err != nil { // validated above
			return sites.Privacy{}, fmt.Errorf("%w: %w", sites.ErrInvalidPrivacy, err)
		}
	}
	r, err := db.q.UpdateSitePrivacy(ctx, pgdb.UpdateSitePrivacyParams{
		OrgID: oid, ID: sid, RetentionMonths: int32(p.RetentionMonths), RespectDnt: p.RespectDNT,
		StoreIpNone: p.StoreIPNone, ExcludedIps: nets, ExcludedUserAgents: p.ExcludedUserAgents,
		ExcludedQueryParams: p.ExcludedQueryParams, AllowedHosts: p.AllowedHosts,
		ConsentMode: p.ConsentMode, LocationDetail: p.LocationDetail,
		CrossDomainLinking: p.CrossDomain, UserIDEnabled: p.UserIDEnabled,
		AcceptWithoutKey:   p.AcceptWithoutKey,
		ReferralExclusions: p.ReferralExclusions, UrlRules: rules,
		RecordingSampleRate: int32(p.RecordingSampleRate), RecordingUnmaskText: p.RecordingUnmaskText, //nolint:gosec // G115: validated 1-100
	})
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return sites.Privacy{}, sites.ErrSiteNotFound
	case errors.As(err, &pgErr) && pgErr.Code == "23514":
		return sites.Privacy{}, fmt.Errorf("%w: %s", sites.ErrInvalidPrivacy, pgErr.ConstraintName)
	case err != nil:
		return sites.Privacy{}, fmt.Errorf("update site privacy: %w", err)
	}
	out := privacy(r.RetentionMonths, r.RespectDnt, r.StoreIpNone, r.ExcludedIps, r.ExcludedUserAgents,
		r.ExcludedQueryParams, r.AllowedHosts, r.RetentionRanAt)
	out.ConsentMode, out.LocationDetail = r.ConsentMode, r.LocationDetail
	out.CrossDomain, out.UserIDEnabled = r.CrossDomainLinking, r.UserIDEnabled
	out.ReferralExclusions, out.URLRules = nonNil(r.ReferralExclusions), urlRules(r.UrlRules)
	out.AcceptWithoutKey = r.AcceptWithoutKey
	out.RecordingSampleRate, out.RecordingUnmaskText = int(r.RecordingSampleRate), r.RecordingUnmaskText
	return out, nil
}

// RetentionDue returns the sites (id, org, Privacy.RetentionMonths) with a retention period whose
// retention job has not finished since dayStart.
func (db *DB) RetentionDue(ctx context.Context, dayStart time.Time) ([]sites.Site, error) {
	rows, err := db.q.RetentionDue(ctx, &dayStart)
	if err != nil {
		return nil, fmt.Errorf("retention due: %w", err)
	}
	out := make([]sites.Site, len(rows))
	for i, r := range rows {
		out[i] = sites.Site{ID: uint32(r.ID), OrgID: uint32(r.OrgID), Privacy: &sites.Privacy{RetentionMonths: int(r.RetentionMonths)}}
	}
	return out, nil
}

// MarkRetentionRan records that the retention job finished for a site at at.
func (db *DB) MarkRetentionRan(ctx context.Context, siteID uint32, at time.Time) error {
	sid, err := dbID(siteID)
	if err != nil {
		return err
	}
	if err := db.q.MarkRetentionRan(ctx, pgdb.MarkRetentionRanParams{ID: sid, RetentionRanAt: &at}); err != nil {
		return fmt.Errorf("mark retention ran: %w", err)
	}
	return nil
}

// TryAdvisoryLock takes the session-level advisory lock key on a dedicated connection without waiting.
// ok is false when another session holds it. unlock releases the lock and the connection; call it once.
func (db *DB) TryAdvisoryLock(ctx context.Context, key int64) (unlock func(), ok bool, err error) {
	conn, err := db.Pool.Acquire(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("advisory lock: acquire: %w", err)
	}
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&ok); err != nil || !ok {
		conn.Release()
		if err != nil {
			return nil, false, fmt.Errorf("advisory lock: %w", err)
		}
		return nil, false, nil
	}
	return func() {
		// Unlock on a fresh context: the caller's may be cancelled. If this fails, closing the
		// connection ends the session and with it the lock.
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(uctx, "SELECT pg_advisory_unlock($1)", key); err != nil {
			_ = conn.Conn().Close(uctx)
		}
		conn.Release()
	}, true, nil
}

func privacy(months int32, dnt, noIP bool, ips []netip.Prefix, uas, params, hosts []string, ranAt *time.Time) sites.Privacy {
	p := sites.Privacy{RetentionMonths: int(months), RespectDNT: dnt, StoreIPNone: noIP,
		ExcludedIPs: make([]string, len(ips)), ExcludedUserAgents: uas, ExcludedQueryParams: params, RetentionRanAt: ranAt,
		AllowedHosts: hosts}
	for i, n := range ips {
		p.ExcludedIPs[i] = n.String()
	}
	if p.ExcludedUserAgents == nil {
		p.ExcludedUserAgents = []string{}
	}
	if p.ExcludedQueryParams == nil {
		p.ExcludedQueryParams = []string{}
	}
	if p.AllowedHosts == nil {
		p.AllowedHosts = []string{}
	}
	return p
}

// nonNil returns s, or an empty list for nil (lists are never null in the API).
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// urlRules decodes the url_rules column; a value it cannot read (never written by UpdatePrivacy) is no rules.
func urlRules(b []byte) []sites.URLRule {
	out := []sites.URLRule{}
	if json.Unmarshal(b, &out) != nil || out == nil {
		return []sites.URLRule{}
	}
	return out
}
