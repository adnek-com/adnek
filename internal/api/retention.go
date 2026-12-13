package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// RetentionInput is the request of runRetention.
type RetentionInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body semantic.RetentionQuery
}

// RetentionOutput is the response of runRetention.
type RetentionOutput struct {
	Body *semantic.RetentionResult
}

func registerRetention(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "runRetention", Method: http.MethodPost, Path: "/api/v1/sites/{id}/retention",
		Summary: "Retention cohorts",
		Description: "A cohort table: people grouped by the day, week or month of their first entry action in the range (first visit, " +
			"a goal or a custom event), and per later period how many of them came back (any visit, a goal or a custom event). " +
			"A person is a consented visitor id (by = visitor) or a user id (by = user): cookieless visitor ids rotate daily, so " +
			"they are never counted. On a group, people are joined across its websites and apps only when the organization " +
			"recognizes that kind of id across them (cross_site_visitors.consented or .user_ids); otherwise each member counts " +
			"its own. Needs stats:read; aggregates only, no ids.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *RetentionInput) (*RetentionOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		if h.o.Retention == nil {
			return nil, huma.Error503ServiceUnavailable("retention is not available")
		}
		scope, err := h.querySites(ctx, []uint32{s.ID})
		if err != nil {
			return nil, err
		}
		q := in.Body
		if q.Timezone == "" {
			q.Timezone = s.Timezone
		}
		q.PerSite = h.retentionPerSite(ctx, s, q.By)
		res, err := h.o.Retention(ctx, scope, q)
		if err != nil {
			return nil, h.funnelQueryError(ctx, "retention", err)
		}
		if h.o.Catalog.VisitorLevel(semantic.Query{Filters: q.Filters}) { // every visitor-data access is audited
			h.audit(ctx, audit.Event{OrgID: scope.OrgID, Action: "visits.read", TargetType: "retention",
				Details: map[string]any{"site_ids": scope.SiteIDs}})
		}
		return &RetentionOutput{Body: res}, nil
	})
}

// retentionPerSite reports whether cohorts on s count each member's people apart: a group whose organization does not
// recognize this kind of id (consented visitor ids for by = visitor, user ids for by = user) across its websites and
// apps. Without the setting (or on errors) the stricter count.
func (h *handlers) retentionPerSite(ctx context.Context, s sites.Site, by string) bool {
	if s.Kind != sites.KindGroup {
		return false
	}
	if h.o.CrossSite == nil {
		return true
	}
	v, err := h.o.CrossSite.OrgCrossSite(ctx, s.OrgID)
	if err != nil {
		slog.WarnContext(ctx, "org cross-site visitors", "err", err)
		return true
	}
	if by == semantic.RetentionByUser {
		return !v.UserIDs
	}
	return !v.Consented
}
