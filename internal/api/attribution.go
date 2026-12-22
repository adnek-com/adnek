package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Conversion attribution (per site) and custom channel rules (per org).

// ChannelRuleStore reads and replaces an org's custom channel rules; SetChannelRules validates (errors wrap
// sites.ErrInvalidChannelRules).
type ChannelRuleStore interface {
	ChannelRules(ctx context.Context, orgID uint32) ([]sites.ChannelRule, error)
	SetChannelRules(ctx context.Context, orgID uint32, rules []sites.ChannelRule) error
}

// AttributionInput is the request of getAttribution.
type AttributionInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body semantic.AttributionQuery
}

// AttributionOutput is the response of getAttribution.
type AttributionOutput struct {
	Body *semantic.Attribution
}

// ChannelRulesBody is an org's custom channel rules.
type ChannelRulesBody struct {
	Rules []sites.ChannelRule `json:"rules" maxItems:"50" nullable:"false" doc:"Ordered rules, first match wins; visits no rule matches keep their built-in channel id."`
}

// ChannelRulesOutput is the response of getChannelRules and updateChannelRules.
type ChannelRulesOutput struct {
	Body ChannelRulesBody
}

// ChannelRulesInput is the request of updateChannelRules.
type ChannelRulesInput struct {
	ID   uint32 `path:"id" doc:"Organization id"`
	Body ChannelRulesBody
}

const attributionDescription = "Credits the conversions of a period (converting visits starting in it: any active goal, one goal or " +
	"orders) to the visits that led to them, grouped by an acquisition dimension (channel by default). Models: last_non_direct " +
	"(default), first_touch, linear, position_based (40/20/40), time_decay (a visit's share halves every half_life_days, " +
	"default 7, before the conversion), last_touch and visit (both the converting visit only). The visits of a person within " +
	"lookback_days (30 or 90) before a conversion count; a person is a user id or a consented visitor id. Cookieless visitor " +
	"ids rotate daily, so cookieless conversions are credited to the converting visit under every model (identified says how " +
	"many were credited across visits). Max range 92 days. Aggregates only."

const channelRulesDescription = "An organization's custom channel rules: ordered, first match wins, each a name and 1-5 conditions " +
	"(all must match) on utm_source, utm_medium, utm_campaign, referrer_host or channel (eq, neq, contains, starts_with, " +
	"ends_with; case-insensitive). Queried as the dimension custom_channel at query time, so they apply to the whole history; " +
	"visits no rule matches keep their built-in channel id. The built-in dimension channel is unchanged."

func registerAttribution(api huma.API, h *handlers) {
	o := h.o
	huma.Register(api, op(huma.Operation{
		OperationID: "getAttribution", Method: http.MethodPost, Path: "/api/v1/sites/{id}/attribution",
		Summary: "Conversion attribution across visits", Description: attributionDescription, Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *AttributionInput) (*AttributionOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		scope, err := h.querySites(ctx, []uint32{s.ID}) // a group: its members, stats:read on each
		if err != nil {
			return nil, err
		}
		if o.Attribution == nil {
			return nil, huma.Error503ServiceUnavailable("attribution is not available")
		}
		q := in.Body
		if q.Timezone == "" {
			q.Timezone = s.Timezone
		}
		res, err := o.Attribution(ctx, scope.OrgID, scope.SiteIDs, q)
		if err != nil {
			return nil, queryError(ctx, err, "query failed")
		}
		return &AttributionOutput{Body: res}, nil
	})

	org := func(ctx context.Context, perm authz.Permission, id uint32) error {
		_, err := h.require(ctx, perm, authz.Org(id))
		if err == nil && o.ChannelRules == nil {
			err = huma.Error503ServiceUnavailable("custom channels are not available")
		}
		return err
	}
	huma.Register(api, op(huma.Operation{
		OperationID: "getChannelRules", Method: http.MethodGet, Path: "/api/v1/orgs/{id}/channel-rules",
		Summary: "Custom channel rules", Description: channelRulesDescription, Tags: []string{"query"},
	}, string(authz.OrgRead), false), func(ctx context.Context, in *OrgPathInput) (*ChannelRulesOutput, error) {
		if err := org(ctx, authz.OrgRead, in.ID); err != nil {
			return nil, err
		}
		rules, err := o.ChannelRules.ChannelRules(ctx, in.ID)
		if err != nil {
			slog.ErrorContext(ctx, "channel rules", "err", err)
			return nil, huma.Error500InternalServerError("could not load the channel rules")
		}
		return &ChannelRulesOutput{Body: ChannelRulesBody{Rules: rules}}, nil
	})
	huma.Register(api, op(huma.Operation{
		OperationID: "updateChannelRules", Method: http.MethodPut, Path: "/api/v1/orgs/{id}/channel-rules",
		Summary: "Replace the custom channel rules", Description: channelRulesDescription + " Needs org:manage; audited as channel_rules.changed.",
		Tags: []string{"query"},
	}, string(authz.OrgManage), false), func(ctx context.Context, in *ChannelRulesInput) (*ChannelRulesOutput, error) {
		if err := org(ctx, authz.OrgManage, in.ID); err != nil {
			return nil, err
		}
		rules := in.Body.Rules
		if rules == nil {
			rules = []sites.ChannelRule{}
		}
		if err := sites.ValidateChannelRules(rules); err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		if err := o.ChannelRules.SetChannelRules(ctx, in.ID, rules); err != nil {
			if errors.Is(err, sites.ErrInvalidChannelRules) {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			slog.ErrorContext(ctx, "set channel rules", "err", err)
			return nil, huma.Error500InternalServerError("could not save the channel rules")
		}
		if o.ChannelRulesChanged != nil {
			o.ChannelRulesChanged(in.ID)
		}
		h.audit(ctx, audit.Event{OrgID: in.ID, Action: "channel_rules.changed", TargetType: "org", TargetID: fmt.Sprint(in.ID),
			Details: map[string]any{"rules": len(rules)}})
		return &ChannelRulesOutput{Body: ChannelRulesBody{Rules: rules}}, nil
	})
}
