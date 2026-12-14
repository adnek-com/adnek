package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// get_attribution: conversions credited across a person's visits (semantic.Engine.Attribution).

// ChannelRuleSource reads an organization's custom channel rules (get_catalog describes them under custom_channel).
type ChannelRuleSource interface {
	ChannelRules(ctx context.Context, orgID uint32) ([]sites.ChannelRule, error)
}

// AttributionInput is the argument of get_attribution.
type AttributionInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	semantic.AttributionQuery
}

const attributionDescription = `Credit the conversions of a period to the visits that led to them, across each person's visits (attribution models).

- conversion: conversions (a visit reaching any active goal, default), goal:<id> (one goal from list_goals; revenue = its value) or orders (ecommerce).
- dimension: what gets the credit: channel (default), custom_channel (the organization's own channel rules, see get_catalog), referrer_host, search_engine, social_network, utm_source, utm_medium, utm_campaign, utm_term, utm_content or entry_page.
- model: last_non_direct (default; the last visit not coming in direct), first_touch, linear (equal shares), position_based (40 % first, 40 % last, 20 % between), time_decay (a visit's share halves every half_life_days before the conversion), last_touch or visit (both: the converting visit only, as query's goal metrics).
- lookback_days: 30 (default) or 90 days before a conversion. half_life_days: time_decay only, default 7 (1-90; ages in whole days).
- from / to: the conversions' days (max 92), timezone default the site's. A connection limited to max_range_days counts lookback_days into the period.
- Without commerce data (organization or connection), orders is refused and revenue is 0.

Returns rows {value, conversions, revenue} (credited, fractions under linear, position_based and time_decay; the rows add up to conversions), plus identified (conversions credited across visits: people with a user id or a consented visitor id) and multi_visit. Say that cookieless visitor ids rotate daily, so cookieless conversions are credited to the converting visit under every model; when identified is small compared to conversions, the models barely differ.` + untrustedNote

func (t tools) getAttribution(ctx context.Context, req *mcp.CallToolRequest, in AttributionInput) (*mcp.CallToolResult, semantic.Attribution, error) {
	p, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, semantic.Attribution{}, err
	}
	site := list[0]
	if list, _, err = t.expand(ctx, p, list); err != nil {
		return nil, semantic.Attribution{}, err
	}
	ids := make([]uint32, len(list))
	for i, s := range list {
		ids[i] = s.ID
	}
	q := in.AttributionQuery
	if q.Timezone == "" {
		q.Timezone = site.Timezone
	}
	// The visits of the lookback before the period are credited in the result: they count towards max_range_days.
	if err := checkWindow(p, q.From, q.To, cmp.Or(q.Lookback, 30), "lookback_days"); err != nil {
		return nil, semantic.Attribution{}, err
	}
	commerce := !slices.Contains(p.DeniedClasses(site.OrgID), semantic.ClassCommerce)
	if !commerce && q.Conversion == "orders" {
		return nil, semantic.Attribution{}, deniedError("conversion orders is commerce data, which this organization or connection " +
			"does not allow over MCP; use conversions or goal:<id> (credited without revenue)")
	}
	res, err := t.o.Attribution(ctx, site.OrgID, ids, q)
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy):
		return nil, semantic.Attribution{}, err
	case errors.Is(err, context.DeadlineExceeded):
		return nil, semantic.Attribution{}, errors.New("query timed out; narrow the date range")
	case err != nil:
		slog.ErrorContext(ctx, "attribution", "err", err)
		return nil, semantic.Attribution{}, errors.New("attribution failed")
	}
	out := *res
	switch {
	case !commerce: // goal values are revenue (commerce): credited conversions only
		out.Revenue, out.HasRevenue, out.Rows = 0, false, slices.Clone(out.Rows)
		for i := range out.Rows {
			out.Rows[i].Revenue = 0
		}
	case out.HasRevenue:
		semantic.CostOf(ctx).AddClasses(semantic.ClassCommerce)
	}
	return nil, out, nil
}
