package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// SiteWriter creates, changes and deletes sites, scoped by org. Writes validate and normalise the site
// (sites.Site.Normalize). Errors: sites.ErrInvalidSite, sites.ErrSiteExists, sites.ErrSiteNotFound.
type SiteWriter interface {
	AddSite(ctx context.Context, orgID uint32, s sites.Site) (sites.Site, error)
	UpdateSite(ctx context.Context, orgID uint32, s sites.Site) (sites.Site, error)
	DeleteSite(ctx context.Context, orgID, siteID uint32) error
	// The trash (sites.TrashRetention): a trashed site is hidden from SiteStore until restored or purged.
	TrashSite(ctx context.Context, orgID, siteID uint32) error
	RestoreSite(ctx context.Context, orgID, siteID uint32) error
	TrashedSites(ctx context.Context, orgID uint32) ([]sites.TrashedSite, error)
}

// SiteEventDeleter deletes all stored events of a site (ClickHouse).
type SiteEventDeleter interface {
	DeleteSiteEvents(ctx context.Context, orgID, siteID uint32) error
}

// siteEventsDeleteTimeout bounds the background deletion of a deleted site's events.
const siteEventsDeleteTimeout = 10 * time.Minute

// SiteCreate is the request body of createSite.
type SiteCreate struct {
	OrgID uint32 `json:"org_id,omitempty" doc:"Organization of the new website, app or group. Optional for tokens (their org) and for users with one organization."`
	Kind  string `json:"kind,omitempty" enum:"website,app,group" doc:"What to add: website (default), app or group (a saved set of websites and apps reported together, listed in site_ids)."`
	Name  string `json:"name" minLength:"1" maxLength:"100" doc:"Display name"`
	// Domain is required for websites and apps; groups have none.
	Domain   string `json:"domain,omitempty" maxLength:"2048" doc:"Websites and apps (required): the host name, e.g. shop.example.com, or for an app its app id (bundle id or package name). A pasted URL is reduced to its host (lower case, no scheme, port or path; international names in punycode, at most 253 characters). Unique within the organization. Groups: omit."`
	Timezone string `json:"timezone,omitempty" maxLength:"64" doc:"IANA time zone of the reports, e.g. Europe/Berlin. Required for websites and apps; a group defaults to its first member's."`
	Currency string `json:"currency,omitempty" pattern:"^[A-Z]{3}$" doc:"ISO 4217 code of revenue values, e.g. EUR. Required for websites and apps; a group defaults to its first member's."`
	// TrackingHost and TrackingHostStrict: docs/tracking/multi-domain.md.
	TrackingHost       string   `json:"tracking_host,omitempty" maxLength:"2048" doc:"Optional first-party tracking host, e.g. adnek.example.com for www.example.com: the website domain's registrable domain or a subdomain of it, not the adnek admin host. Pending until verified by DNS TXT (verifyTrackingHost)."`
	TrackingHostStrict bool     `json:"tracking_host_strict,omitempty" doc:"Accept this website's or app's events only via tracking_host."`
	Preset             string   `json:"preset,omitempty" enum:"blog,shop,saas,landing" doc:"Websites only: what the website is for; seeds the features once and is not stored (default blog: behavior, internal_search, insights; shop adds ecommerce, funnels, performance; saas adds funnels, performance; landing adds funnels). Apps start with app, funnels, behavior, internal_search, insights; groups with funnels, behavior, internal_search, insights."`
	Features           []string `json:"features,omitempty" maxItems:"16" doc:"Features to turn on instead of the preset's (see the site's features field)."`
	SiteIDs            []uint32 `json:"site_ids,omitempty" maxItems:"100" doc:"Groups only (required): the 2-100 websites and apps in the group (site ids of the organization, no groups). Needs stats:read on each."`
	// Profile is the 0.0.x field; it maps to kind and preset (sites.LegacyProfile).
	Profile string `json:"profile,omitempty" enum:"website,shop,saas,landing,app" deprecated:"true" doc:"Deprecated (0.0.x), use kind and preset: website = kind website with preset blog, shop/saas/landing = that preset, app = kind app."`
}

// SiteCreateInput is the request of createSite.
type SiteCreateInput struct {
	Body SiteCreate
}

// CreatedSite is a new site with its tracking snippet.
type CreatedSite struct {
	Site
	Snippet     string `json:"snippet" doc:"Setup code: for websites the tracking code to add to the <head> of every page; for apps the Flutter package setup (snippet_kind); empty for groups."`
	SnippetKind string `json:"snippet_kind" enum:"html,flutter" doc:"What snippet holds: html (the adnek.js script tag) or flutter (pubspec.yaml dependency and the lines for main.dart)."`
}

// CreatedSiteOutput is the response of createSite.
type CreatedSiteOutput struct {
	Body CreatedSite
}

// SitePatch changes some fields of a site; omitted fields stay. Same rules as createSite.
type SitePatch struct {
	Name     *string `json:"name,omitempty" minLength:"1" maxLength:"100"`
	Domain   *string `json:"domain,omitempty" minLength:"1" maxLength:"2048"`
	Timezone *string `json:"timezone,omitempty" minLength:"1" maxLength:"64"`
	Currency *string `json:"currency,omitempty" pattern:"^[A-Z]{3}$"`
	// VisitorLogEnabled is the visitor-log switch; off denies visits:read on the site.
	VisitorLogEnabled  *bool     `json:"visitor_log_enabled,omitempty" doc:"Record individual visits for the visits log; off = aggregated reports only"`
	TrackingHost       *string   `json:"tracking_host,omitempty" maxLength:"2048" doc:"First-party tracking host (same rules as createSite); empty string removes it and turns strict mode off."`
	TrackingHostStrict *bool     `json:"tracking_host_strict,omitempty" doc:"Accept this site's events only via tracking_host (needs one)."`
	Features           *[]string `json:"features,omitempty" maxItems:"16" doc:"The complete list of features that are on (replaces the current list). Data collection is not affected."`
	SiteIDs            *[]uint32 `json:"site_ids,omitempty" minItems:"2" maxItems:"100" doc:"Groups only: the complete list of its websites and apps (replaces the current list; stats:read on each). Not for the automatic group (all)."`
	CrossSite          *bool     `json:"cross_site,omitempty" doc:"Websites and apps: include in (true) or exclude from (false) the organization's cross-site visitors setting. Ids already stored keep their scope."`
	HeatmapSample      *int      `json:"heatmap_sample,omitempty" minimum:"1" maximum:"100" doc:"Websites: percent of page loads that capture heatmap data while the heatmaps feature is on (1-100). Changes the snippet (data-heatmaps)."`
}

// SitePatchInput is the request of updateSite.
type SitePatchInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body SitePatch
}

// SiteDeleteInput is the request of deleteSite.
type SiteDeleteInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body struct {
		ConfirmName string `json:"confirm_name" minLength:"1" maxLength:"100" doc:"The site's current name, typed by the user to confirm"`
	}
}

// TrashedSitesOutput lists an org's trashed sites.
type TrashedSitesOutput struct {
	Body struct {
		Sites []sites.TrashedSite `json:"sites" nullable:"false"`
	}
}

// TrashedSiteInput addresses a site in an org's trash.
type TrashedSiteInput struct {
	OrgID uint32 `path:"org_id"`
	ID    uint32 `path:"id" doc:"The trashed website, app or group (site id)"`
}

const trashDescription = "A site in the trash is hidden from every list, report, export and MCP tool, and the collector " +
	"drops its events (reason site_deleted). Owners and admins restore it within 30 days; then it and all its data are " +
	"deleted for good."

const siteWritesDescription = "Domains are unique within an organization (409 otherwise). A new tracking host is pending until the " +
	"organization verifies it by DNS TXT (verifyTrackingHost). The collector accepts events for a new site right away."

// TrackingOrigin is where a site's browsers load adnek.js from and send events to: https://<tracking host> once verified, or
// baseURL (ADNEK_BASE_URL) without one or while it is pending.
func TrackingOrigin(baseURL string, s sites.Site) string {
	if h := s.ServedHost(); h != "" {
		return "https://" + h
	}
	return strings.TrimRight(baseURL, "/")
}

// adminHostError rejects a tracking host that is one of the instance's admin hosts (it would serve the collector
// only and lock everybody out of the UI). Other errors are the store's (sites.Site.Normalize).
func (h *handlers) adminHostError(host string) error {
	if n, err := sites.NormalizeDomain(host); err == nil && slices.Contains(h.o.AdminHosts, n) {
		return huma.Error422UnprocessableEntity("tracking_host cannot be the host of this adnek instance (" + n + "); use a host on the site's own domain, e.g. adnek.<site domain>")
	}
	return nil
}

func registerSiteWrites(api huma.API, h *handlers) {
	o := h.o
	available := func() error {
		if o.SiteWriter == nil {
			return huma.Error503ServiceUnavailable("site management is not available")
		}
		return nil
	}
	changed := func() {
		if o.SitesChanged != nil {
			o.SitesChanged()
		}
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "createSite", Method: http.MethodPost, Path: "/api/v1/sites", DefaultStatus: http.StatusCreated,
		Summary: "Add a website, app or group", Description: "Returns it with its tracking snippet (none for groups). " + siteWritesDescription + " " + groupsDescription,
		Tags: []string{"sites"},
	}, string(authz.SitesCreate), false), func(ctx context.Context, in *SiteCreateInput) (*CreatedSiteOutput, error) {
		p, err := principal(ctx)
		if err != nil {
			return nil, err
		}
		orgID := in.Body.OrgID
		if orgID == 0 {
			orgs := readableOrgs(p)
			if len(orgs) != 1 {
				return nil, huma.Error422UnprocessableEntity("org_id is required when you belong to several organizations")
			}
			orgID = orgs[0]
		}
		if _, err := h.require(ctx, authz.SitesCreate, authz.Org(orgID)); err != nil {
			return nil, err
		}
		if err := available(); err != nil {
			return nil, err
		}
		b := in.Body
		if b.Profile != "" && b.Kind == "" && b.Preset == "" { // 0.0.x request
			kind, preset, ok := sites.LegacyProfile(b.Profile)
			if !ok {
				return nil, huma.Error422UnprocessableEntity("unknown profile; use kind and preset")
			}
			b.Kind, b.Preset = kind, preset
		}
		if b.Kind == sites.KindGroup {
			return h.createGroup(ctx, p, orgID, b)
		}
		if b.Domain == "" || b.Timezone == "" || b.Currency == "" || len(b.SiteIDs) > 0 {
			return nil, huma.Error422UnprocessableEntity("a website or app needs domain, timezone and currency, and takes no site_ids")
		}
		if err := h.adminHostError(b.TrackingHost); err != nil {
			return nil, err
		}
		ns := sites.Site{Kind: b.Kind, Name: b.Name, Domain: b.Domain, Timezone: b.Timezone, Currency: b.Currency,
			TrackingHost: b.TrackingHost, TrackingHostStrict: b.TrackingHostStrict}
		err = ns.ApplyPreset(b.Preset)
		if err == nil && b.Features != nil {
			err = ns.SetFeatures(b.Features)
		}
		if err != nil {
			return nil, siteWriteError(ctx, err)
		}
		s, err := o.SiteWriter.AddSite(ctx, orgID, ns)
		if err != nil {
			return nil, siteWriteError(ctx, err)
		}
		details := map[string]any{"name": s.Name, "domain": s.Domain, "kind": s.Kind, "features": s.FeatureList()}
		if s.TrackingHost != "" {
			details["tracking_host"], details["tracking_host_strict"] = s.TrackingHost, s.TrackingHostStrict
		}
		h.audit(ctx, audit.Event{OrgID: orgID, SiteID: s.ID, Action: "site.created", TargetType: "site", TargetID: fmt.Sprint(s.ID),
			Details: details})
		changed()
		return &CreatedSiteOutput{Body: CreatedSite{Site: Site{Site: s, Features: s.FeatureList()}, Snippet: h.snippet(ctx, s), SnippetKind: sites.SnippetKind(s)}}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateSite", Method: http.MethodPatch, Path: "/api/v1/sites/{id}",
		Summary: "Change a website, app or group", Description: "Omitted fields stay as they are. A group takes name, timezone, currency, features and site_ids only; the automatic " +
			"group (all) takes timezone, currency and features. " +
			"A new time zone applies to all reports, including past days. Turning the visitor log off stops visitor-level " +
			"reads (visits log, profiles) on the site at once. A tracking host is served by every collector within " +
			"ADNEK_SITE_REFRESH_INTERVAL; check it with checkTrackingHost. " + siteWritesDescription,
		Tags: []string{"sites"},
	}, string(authz.SitesManage), false), func(ctx context.Context, in *SitePatchInput) (*SiteOutput, error) {
		p, s, err := h.site(ctx, authz.SitesManage, in.ID)
		if err != nil {
			return nil, err
		}
		if err := available(); err != nil {
			return nil, err
		}
		before := s
		b := in.Body
		if s.Kind == sites.KindGroup {
			return h.updateGroup(ctx, p, s, b)
		}
		if b.SiteIDs != nil {
			return nil, huma.Error422UnprocessableEntity("site_ids is for groups only")
		}
		set(&s.Name, b.Name)
		set(&s.Domain, b.Domain)
		set(&s.Timezone, b.Timezone)
		set(&s.Currency, b.Currency)
		set(&s.VisitorLogEnabled, b.VisitorLogEnabled)
		set(&s.TrackingHost, b.TrackingHost)
		set(&s.TrackingHostStrict, b.TrackingHostStrict)
		set(&s.CrossSite, b.CrossSite)
		set(&s.HeatmapSample, b.HeatmapSample)
		if b.Features != nil {
			if err := s.SetFeatures(*b.Features); err != nil {
				return nil, siteWriteError(ctx, err)
			}
		}
		if b.TrackingHost != nil {
			if err := h.adminHostError(*b.TrackingHost); err != nil {
				return nil, err
			}
		}
		if s.TrackingHostStrict && strings.TrimSpace(s.TrackingHost) == "" && b.TrackingHostStrict != nil {
			return nil, huma.Error422UnprocessableEntity("tracking_host_strict needs a tracking_host")
		}
		if s, err = o.SiteWriter.UpdateSite(ctx, s.OrgID, s); err != nil {
			return nil, siteWriteError(ctx, err)
		}
		diff := map[string]any{}
		for k, v := range map[string][2]string{"name": {before.Name, s.Name}, "domain": {before.Domain, s.Domain},
			"timezone": {before.Timezone, s.Timezone}, "currency": {before.Currency, s.Currency},
			"tracking_host": {before.TrackingHost, s.TrackingHost}} {
			if v[0] != v[1] {
				diff[k] = map[string]string{"from": v[0], "to": v[1]}
			}
		}
		if before.VisitorLogEnabled != s.VisitorLogEnabled {
			diff["visitor_log_enabled"] = map[string]bool{"from": before.VisitorLogEnabled, "to": s.VisitorLogEnabled}
		}
		if before.Features != s.Features {
			diff["features"] = map[string][]string{"from": before.FeatureList(), "to": s.FeatureList()}
		}
		if before.TrackingHostStrict != s.TrackingHostStrict {
			diff["tracking_host_strict"] = map[string]bool{"from": before.TrackingHostStrict, "to": s.TrackingHostStrict}
		}
		if before.CrossSite != s.CrossSite {
			diff["cross_site"] = map[string]bool{"from": before.CrossSite, "to": s.CrossSite}
		}
		if before.HeatmapSample != s.HeatmapSample {
			diff["heatmap_sample"] = map[string]int{"from": before.HeatmapSample, "to": s.HeatmapSample}
		}
		if len(diff) > 0 {
			h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "site.updated", TargetType: "site", TargetID: fmt.Sprint(s.ID), Details: diff})
			changed()
		}
		return &SiteOutput{Body: WithActivity(ctx, []sites.Site{s}, h.activity, s.OrgID)[0]}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteSite", Method: http.MethodDelete, Path: "/api/v1/sites/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete a site and all its data",
		Description: "Deletes the site with its goals and settings, then all its events in the background, at once and " +
			"without the trash. Also takes a site in the trash (its \"Delete permanently\"). The adnek UI moves sites to " +
			"the trash first (trashSite). confirm_name must equal the site's name. Cannot be undone. Browser session " +
			"only, with a recent sign-in (401 reauth_required otherwise); API tokens and OAuth clients get 403 session_required.",
		Tags: []string{"sites"},
	}, string(authz.SitesDelete), true), func(ctx context.Context, in *SiteDeleteInput) (*struct{}, error) {
		s, err := h.siteOrTrashed(ctx, authz.SitesDelete, in.ID, authz.Sensitive) // irreversible: no token may do it
		if err != nil {
			return nil, err
		}
		if err := available(); err != nil {
			return nil, err
		}
		if s.All {
			return nil, huma.Error422UnprocessableEntity("the automatic group of all websites and apps cannot be deleted")
		}
		if strings.TrimSpace(in.Body.ConfirmName) != s.Name {
			return nil, huma.Error422UnprocessableEntity("confirm_name does not match the site name")
		}
		if err := o.SiteWriter.DeleteSite(ctx, s.OrgID, s.ID); err != nil {
			return nil, siteWriteError(ctx, err)
		}
		ev := audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "site.deleted", TargetType: "site", TargetID: fmt.Sprint(s.ID),
			Details: map[string]any{"name": s.Name, "domain": s.Domain}}
		h.audit(ctx, ev)
		changed()
		h.deleteSiteEvents(ctx, ev)
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "trashSite", Method: http.MethodPost, Path: "/api/v1/sites/{id}/trash", DefaultStatus: http.StatusNoContent,
		Summary: "Move a site to the trash", Description: trashDescription + " confirm_name must equal the site's name. A browser " +
			"session, or an MCP client's delete_site once a person approved it in adnek; API tokens get 403 session_required.",
		Tags: []string{"sites"},
	}, string(authz.SitesDelete), true), func(ctx context.Context, in *SiteDeleteInput) (*struct{}, error) {
		p, s, err := h.site(ctx, authz.SitesDelete, in.ID)
		if err != nil {
			return nil, err
		}
		// A person: the session itself, or the approver an approved MCP change runs as (its requester is p.Agent, which
		// must hold sites:delete too). Not session-only by flag: that would refuse the approved change for its agent.
		if p.Cred.Type != authz.CredSession {
			return nil, problem(http.StatusForbidden, authz.ReasonSessionRequired, "only a person can move a site to the trash")
		}
		if err := available(); err != nil {
			return nil, err
		}
		if s.All {
			return nil, huma.Error422UnprocessableEntity("the automatic group of all websites and apps cannot be deleted")
		}
		if strings.TrimSpace(in.Body.ConfirmName) != s.Name {
			return nil, huma.Error422UnprocessableEntity("confirm_name does not match the site name")
		}
		if err := o.SiteWriter.TrashSite(ctx, s.OrgID, s.ID); err != nil {
			return nil, siteWriteError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "site.trashed", TargetType: "site", TargetID: fmt.Sprint(s.ID),
			Details: map[string]any{"name": s.Name, "domain": s.Domain, "purge_after_days": int(sites.TrashRetention.Hours() / 24)}})
		changed()
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "listTrashedSites", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/trash",
		Summary: "List the sites in the trash", Description: trashDescription, Tags: []string{"sites"},
	}, string(authz.SitesDelete), false), func(ctx context.Context, in *OrgInput) (*TrashedSitesOutput, error) {
		if _, err := h.require(ctx, authz.SitesDelete, authz.Org(in.OrgID)); err != nil {
			return nil, err
		}
		if err := available(); err != nil {
			return nil, err
		}
		list, err := o.SiteWriter.TrashedSites(ctx, in.OrgID)
		if err != nil {
			return nil, siteWriteError(ctx, err)
		}
		out := &TrashedSitesOutput{}
		out.Body.Sites = append([]sites.TrashedSite{}, list...)
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "restoreSite", Method: http.MethodPost, Path: "/api/v1/orgs/{org_id}/trash/{id}/restore",
		DefaultStatus: http.StatusNoContent, Summary: "Restore a site from the trash",
		Description: "The site, its settings and its data are back as they were; events sent meanwhile were dropped. " +
			"Owners and admins, browser session only.",
		Tags: []string{"sites"},
	}, string(authz.SitesDelete), true), func(ctx context.Context, in *TrashedSiteInput) (*struct{}, error) {
		if _, err := h.require(ctx, authz.SitesDelete, authz.Site(in.OrgID, in.ID, false), authz.SessionOnly); err != nil {
			return nil, err
		}
		if err := available(); err != nil {
			return nil, err
		}
		if err := o.SiteWriter.RestoreSite(ctx, in.OrgID, in.ID); err != nil {
			return nil, siteWriteError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, SiteID: in.ID, Action: "site.restored", TargetType: "site", TargetID: fmt.Sprint(in.ID)})
		changed()
		return nil, nil
	})
}

// deleteSiteEvents deletes the events of a deleted site (ev: its site.deleted audit event) in the background and
// audits site.events_deleted. The site is gone from Postgres, so reports and the collector no longer see it.
// This is the fast path only: the delete also queued the site in pending_site_deletions (trigger, same
// transaction), and the worker's retention job deletes it again until it succeeds (SEC-06), so a crash, restart
// or timeout here cannot leave the rows behind.
func (h *handlers) deleteSiteEvents(ctx context.Context, ev audit.Event) {
	if h.o.SiteEvents == nil {
		return
	}
	go func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), siteEventsDeleteTimeout)
		defer cancel()
		ev.Action, ev.Details = "site.events_deleted", nil
		if err := h.o.SiteEvents.DeleteSiteEvents(dctx, ev.OrgID, ev.SiteID); err != nil {
			slog.ErrorContext(dctx, "delete site events", "org_id", ev.OrgID, "site_id", ev.SiteID, "err", err)
			ev.Outcome, ev.Details = audit.Failure, map[string]any{"error": err.Error()}
		} else {
			slog.InfoContext(dctx, "site events deleted", "org_id", ev.OrgID, "site_id", ev.SiteID)
		}
		h.audit(dctx, ev)
	}()
}

// siteWriteError maps store errors to problem responses.
func siteWriteError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, sites.ErrSiteNotFound):
		return errNotFound("site")
	case errors.Is(err, sites.ErrSiteExists):
		return huma.Error409Conflict(sites.ErrSiteExists.Error())
	case errors.Is(err, sites.ErrTrackingHostTaken):
		return huma.Error409Conflict(sites.ErrTrackingHostTaken.Error())
	case errors.Is(err, sites.ErrInvalidSite):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), sites.ErrInvalidSite.Error()+": "))
	}
	slog.ErrorContext(ctx, "site store", "err", err)
	return huma.Error500InternalServerError("site operation failed")
}
