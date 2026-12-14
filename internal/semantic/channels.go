package semantic

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

// Custom channels: an org's ordered channel rules (sites.ChannelRule) read at query time as the visit-level dimension
// custom_channel. The first matching rule names the channel; a visit no rule matches keeps its built-in channel id, so
// the dimension always covers every visit. Decided per query, so rule changes apply to the whole history.

// customChannelDim is the id of the custom channel dimension.
const customChannelDim = "custom_channel"

// ChannelRuleSource loads an org's custom channel rules in order.
type ChannelRuleSource interface {
	ChannelRules(ctx context.Context, orgID uint32) ([]sites.ChannelRule, error)
}

// customChannelDimension is the catalog entry; its column is built per catalog (customChannel).
func customChannelDimension() Dimension {
	return Dimension{ID: customChannelDim, Name: "Custom channel", Type: "string", Class: ClassAggregate, session: true,
		Description: "Channel by the organization's own rules, e.g. Influencer; else the built-in channel id.",
		Details: "The organization's custom channel rules (Settings › Organization › Custom channels, API " +
			"GET /api/v1/orgs/{id}/channel-rules) are tested in order on the visit's utm_source, utm_medium, utm_campaign, " +
			"referrer host and built-in channel (case-insensitive); the first match names the channel. Visits no rule matches " +
			"keep their built-in channel id (direct, search, ...). Applied at query time, so it covers past visits. " +
			"Visit-level: taken from the first action of the visit.",
		column: channelStored}
}

// customChannel is the custom channel dimension of c: a multiIf over its rules that falls back to c's channel.
// Rule values and names are inlined as unhex('<hex>') literals: hex digits only, so nothing a user typed reaches the
// SQL text (session mode inlines dimension columns, so bound args are not an option here).
func (c *Catalog) customChannel() Dimension {
	d := c.dimByID[customChannelDim]
	d.column = c.channelColumn()
	if len(c.channelRules) == 0 {
		return d
	}
	var b strings.Builder
	b.WriteString("multiIf(")
	for _, r := range c.channelRules {
		conds := make([]string, 0, len(r.Conditions))
		for _, cd := range r.Conditions {
			conds = append(conds, channelCondSQL(cd, d.column))
		}
		b.WriteString("(" + strings.Join(conds, " AND ") + "), " + hexLiteral(r.Name) + ", ")
	}
	b.WriteString(d.column + ")")
	d.column = b.String()
	return d
}

// channelCondSQL is the trusted SQL of one rule condition; channel is the built-in channel expression.
func channelCondSQL(cd sites.ChannelCondition, channel string) string {
	field := cd.Field // validated, but never trusted as SQL: map to known columns only
	switch cd.Field {
	case sites.ChannelFieldUTMSource, sites.ChannelFieldUTMMedium, sites.ChannelFieldUTMCampaign, sites.ChannelFieldReferrerHost:
	case sites.ChannelFieldChannel:
		field = "(" + channel + ")"
	default:
		return "0"
	}
	f, v := "lowerUTF8("+field+")", hexLiteral(strings.ToLower(cd.Value))
	switch cd.Op {
	case sites.CondEq:
		return f + " = " + v
	case sites.CondNeq:
		return f + " != " + v
	case sites.CondContains:
		return "position(" + f + ", " + v + ") > 0"
	case sites.CondStartsWith:
		return "startsWith(" + f + ", " + v + ")"
	case sites.CondEndsWith:
		return "endsWith(" + f + ", " + v + ")"
	}
	return "0"
}

// hexLiteral is s as a ClickHouse String expression made of hex digits only.
func hexLiteral(s string) string { return "unhex('" + hex.EncodeToString([]byte(s)) + "')" }

// withChannelRules returns a copy of c whose custom_channel applies rules.
func (c *Catalog) withChannelRules(rules []sites.ChannelRule) *Catalog {
	cp := *c
	cp.channelRules = rules
	return &cp
}

// usesCustomChannel reports whether q groups or filters by custom_channel.
func usesCustomChannel(q Query) bool {
	return slices.Contains(q.Dimensions, customChannelDim) || slices.Contains(filterDims(q.Filters), customChannelDim)
}

// UseChannelRules makes custom_channel apply each org's rules from src, cached per org for ttl. Without it
// custom_channel equals the built-in channel.
func (e *Engine) UseChannelRules(src ChannelRuleSource, ttl time.Duration) {
	e.channelRules = newOrgCache(src.ChannelRules, ttl)
}

// ForgetChannelRules drops the cached rules of an org (call after writing them).
func (e *Engine) ForgetChannelRules(orgID uint32) {
	if e.channelRules != nil {
		e.channelRules.forget(orgID)
	}
}

// rulesCatalog is cat with org orgID's channel rules when q uses custom_channel, else cat.
func (e *Engine) rulesCatalog(ctx context.Context, orgID uint32, cat *Catalog, q Query) (*Catalog, error) {
	if e.channelRules == nil || !usesCustomChannel(q) {
		return cat, nil
	}
	rules, err := e.channelRules.get(ctx, orgID, false)
	if err != nil {
		return nil, fmt.Errorf("load channel rules: %w", err)
	}
	return cat.withChannelRules(rules), nil
}

// ChannelRulesDimensions returns dims with the custom_channel entry listing rules in its details (an org's catalog).
func ChannelRulesDimensions(dims []Dimension, rules []sites.ChannelRule) []Dimension {
	out := slices.Clone(dims)
	for i := range out {
		if out[i].ID != customChannelDim || len(rules) == 0 {
			continue
		}
		var b strings.Builder
		b.WriteString(" This organization's rules, first match wins:")
		for n, r := range rules {
			conds := make([]string, len(r.Conditions))
			for j, c := range r.Conditions {
				conds[j] = fmt.Sprintf("%s %s %q", c.Field, c.Op, c.Value)
			}
			fmt.Fprintf(&b, " %d. %s → %q;", n+1, strings.Join(conds, " and "), r.Name)
		}
		out[i].Details += strings.TrimSuffix(b.String(), ";") + "."
	}
	return out
}
