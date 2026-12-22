package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Cross-site visitors (the organization setting that lets included websites and apps share visitor identity) and
// journeys, the person-level report of a group.

// CrossSiteStore keeps the organization setting (Postgres 00070).
type CrossSiteStore interface {
	OrgCrossSite(ctx context.Context, orgID uint32) (sites.OrgCrossSite, error)
	SetOrgCrossSite(ctx context.Context, orgID uint32, v sites.CrossSiteVisitors, confirm bool, userID int64) (sites.OrgCrossSite, error)
	// CrossSiteHosts lists the domains and allowed hosts of the org's included websites (the snippet's data-cross-domain).
	CrossSiteHosts(ctx context.Context, orgID uint32) ([]string, error)
}

// CrossSitePaused is an included website or app whose compliance preset pauses identity sharing for it.
type CrossSitePaused struct {
	SiteID uint32 `json:"site_id"`
	Preset string `json:"preset" enum:"cnil,strict_eu" doc:"The preset that forbids tracking a person across sites."`
}

// OrgCrossSiteInfo is an organization's cross-site visitors setting (getOrg, updateOrg).
type OrgCrossSiteInfo struct {
	CrossSiteVisitors sites.CrossSiteVisitors `json:"cross_site_visitors" doc:"Recognize visitors across websites and apps: the identity mechanisms that are on for the websites and apps included (their cross_site switch). Off by default."`
	ConfirmedAt       *time.Time              `json:"controller_confirmed_at" doc:"When the owner last confirmed that the organization's websites and apps belong to one data controller; null before the first confirmation."`
	ConfirmedBy       *int64                  `json:"controller_confirmed_by" doc:"User id of that owner; null once the user is deleted or before the first confirmation."`
	Paused            []CrossSitePaused       `json:"cross_site_paused" nullable:"false" doc:"Included websites and apps that use the CNIL exemption or Strict EU preset: identity is not shared for them until they use another preset."`
}

// crossSiteInfo returns org orgID's setting with its paused sites; nil when the store is missing or fails (logged).
func (h *handlers) crossSiteInfo(ctx context.Context, orgID uint32) *OrgCrossSiteInfo {
	if h.o.CrossSite == nil {
		return nil
	}
	ctx = authz.WithTenant(ctx, orgID)
	v, err := h.o.CrossSite.OrgCrossSite(ctx, orgID)
	if err != nil {
		slog.ErrorContext(ctx, "org cross-site visitors", "err", err)
		return nil
	}
	out := &OrgCrossSiteInfo{CrossSiteVisitors: v.CrossSiteVisitors, ConfirmedAt: v.ConfirmedAt, ConfirmedBy: v.ConfirmedBy, Paused: []CrossSitePaused{}}
	if h.o.Privacy == nil {
		return out
	}
	list, err := h.o.Sites.ListSitesByOrg(ctx, orgID)
	if err != nil {
		slog.ErrorContext(ctx, "list sites", "err", err)
		return out
	}
	for _, s := range list {
		if !s.CrossSite || s.Kind == sites.KindGroup {
			continue
		}
		// ponytail: one privacy read per included site; a list query if organizations grow past a few hundred sites.
		if pr, err := h.o.Privacy.GetPrivacy(ctx, orgID, s.ID); err == nil {
			if c := sites.CrossSiteConflict(pr); c != "" {
				out.Paused = append(out.Paused, CrossSitePaused{SiteID: s.ID, Preset: c})
			}
		}
	}
	return out
}

// setCrossSite changes org orgID's setting (updateOrg): owner only, session with step-up (security:manage); turning
// a mechanism on needs confirmed (the controller confirmation, renewed and audited).
func (h *handlers) setCrossSite(ctx context.Context, orgID uint32, v sites.CrossSiteVisitors, confirmed bool) error {
	p, err := h.require(ctx, authz.SecurityManage, authz.Org(orgID))
	if err != nil {
		return err
	}
	if h.o.CrossSite == nil {
		return huma.Error503ServiceUnavailable("cross-site visitors are not available")
	}
	old, err := h.o.CrossSite.OrgCrossSite(ctx, orgID)
	if err != nil {
		slog.ErrorContext(ctx, "org cross-site visitors", "err", err)
		return huma.Error500InternalServerError("could not load the cross-site visitors setting")
	}
	if v.Widens(old.CrossSiteVisitors) && !confirmed {
		return huma.Error422UnprocessableEntity("turning on recognizing visitors across websites and apps needs controller_confirmed: " +
			"confirm that all websites and apps of this organization belong to one data controller")
	}
	if v == old.CrossSiteVisitors && !confirmed {
		return nil
	}
	if _, err := h.o.CrossSite.SetOrgCrossSite(ctx, orgID, v, confirmed, p.UserID); err != nil {
		slog.ErrorContext(ctx, "set org cross-site visitors", "err", err)
		return huma.Error500InternalServerError("could not save the cross-site visitors setting")
	}
	h.audit(ctx, audit.Event{OrgID: orgID, Action: "cross_site.changed", TargetType: "org", TargetID: fmt.Sprint(orgID),
		Details: map[string]any{"cookieless": v.Cookieless, "consented": v.Consented, "user_ids": v.UserIDs,
			"before": old.CrossSiteVisitors, "controller_confirmed": confirmed}})
	if h.o.SitesChanged != nil {
		h.o.SitesChanged() // the collector's registry picks up the identity change now
	}
	return nil
}

// JourneysInput is the request of getJourneys.
type JourneysInput struct {
	SiteID     uint32 `query:"site_id" required:"true" doc:"The group (site id of kind group, e.g. All websites and apps)."`
	From       string `query:"from" required:"true" doc:"First day, YYYY-MM-DD, inclusive."`
	To         string `query:"to" required:"true" doc:"Last day, YYYY-MM-DD, inclusive. Max range 92 days."`
	Timezone   string `query:"timezone" doc:"IANA time zone of the day boundaries; default the group's."`
	WindowDays int    `query:"window_days" doc:"Assisted conversions: days before a conversion that count; default 7, 1-30."`
}

// JourneysOutput is the response of getJourneys.
type JourneysOutput struct {
	Body struct {
		*semantic.Journeys
		Estimated bool `json:"estimated" doc:"True when cookieless ids are shared: people across websites and apps are an estimate (same network and browser, same day only)."`
	}
}

func registerJourneys(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "getJourneys", Method: http.MethodGet, Path: "/api/v1/journeys",
		Summary: "Journeys across a group's websites and apps",
		Description: "People across the group (deduplicated by visitor id) next to the sum of each member's visitors, flows of people " +
			"between the members (consecutive visits) and assisted conversions (a converting visit on one member preceded by the same " +
			"person's visit on another within window_days). People are joined only by the visitor ids the organization's cross-site " +
			"visitors setting shares (cross_site); with it off they are counted once per website or app. Needs stats:read on every " +
			"member (else 403). Aggregates only.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *JourneysInput) (*JourneysOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.SiteID)
		if err != nil {
			return nil, err
		}
		if s.Kind != sites.KindGroup {
			return nil, huma.Error422UnprocessableEntity("site_id must be a group: journeys run across a group's websites and apps")
		}
		scope, err := h.querySites(ctx, []uint32{s.ID})
		if err != nil {
			return nil, err
		}
		if h.o.Journeys == nil {
			return nil, huma.Error503ServiceUnavailable("journeys are not available")
		}
		tz := in.Timezone
		if tz == "" {
			tz = s.Timezone
		}
		res, err := h.o.Journeys(ctx, scope.OrgID, scope.SiteIDs, semantic.JourneysQuery{From: in.From, To: in.To, Timezone: tz, WindowDays: in.WindowDays})
		if err != nil {
			return nil, queryError(ctx, err, "query failed")
		}
		out := &JourneysOutput{}
		out.Body.Journeys = res
		if h.o.CrossSite != nil {
			v, err := h.o.CrossSite.OrgCrossSite(ctx, scope.OrgID)
			if err != nil && !errors.Is(err, context.Canceled) {
				slog.WarnContext(ctx, "org cross-site visitors", "err", err)
			}
			res.CrossSite, out.Body.Estimated = v.Any(), v.Cookieless
		}
		return out, nil
	})
}

// perSite reports whether a funnel over scope counts each member's visitors apart: a group whose org shares no visitor
// identity (semantic.FunnelRun.PerSite). Websites and apps are one site either way.
func (h *handlers) perSite(ctx context.Context, s sites.Site) bool {
	if s.Kind != sites.KindGroup || h.o.CrossSite == nil {
		return false
	}
	v, err := h.o.CrossSite.OrgCrossSite(ctx, s.OrgID)
	if err != nil {
		slog.WarnContext(ctx, "org cross-site visitors", "err", err)
		return true // the stricter count
	}
	return !v.Any()
}
