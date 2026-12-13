package semantic

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

// Attribution: conversions (and their revenue) credited to the visits that led to them, across a person's visits.
// A person is a user id, or a consented visitor id (with the user id it carried in any visit, if one did). Cookieless
// visitor ids rotate daily and are never joined across visits: such conversions keep the converting visit as their
// only touch, which is the visit-level reading of the goal reports. Computed at query time from stored events, so a
// model or a new goal applies to the whole history.

// Attribution models.
const (
	ModelVisit         = "visit"           // the converting visit (visit level, as goal reports without attribution)
	ModelFirstTouch    = "first_touch"     // the first visit in the lookback window
	ModelLastNonDirect = "last_non_direct" // the last visit whose channel is not direct; the converting visit if all are
	ModelLinear        = "linear"          // every visit the same share
	ModelPositionBased = "position_based"  // 40 % first, 40 % last, 20 % shared by the visits between
)

// Attribution limits.
const (
	attributionMaxDays     = 92
	attributionVisitCap    = 1000  // visits per person read (ponytail: an arbitrary 1000 of a heavier person's)
	attributionTouchCap    = 50    // touches per conversion: the last 50 visits of the window
	attributionMaxPaths    = 50000 // distinct (path, identified) groups read; more sets Truncated
	attributionDefaultRows = 100
	attributionMaxRows     = 1000
)

// attributionDims are the acquisition dimensions a conversion can be credited to (visit-level, aggregate).
var attributionDims = []string{"channel", customChannelDim, "referrer_host", "search_engine", "social_network",
	"utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content", "entry_page"}

// AttributionQuery asks how conversions of a period are credited to the visits before them.
type AttributionQuery struct {
	From       string `json:"from" doc:"First day of the conversions, YYYY-MM-DD, inclusive." jsonschema:"First day of the conversions, YYYY-MM-DD, inclusive."`
	To         string `json:"to" doc:"Last day, YYYY-MM-DD, inclusive. Max range 92 days." jsonschema:"Last day, YYYY-MM-DD, inclusive (max 92 days)."`
	Timezone   string `json:"timezone,omitempty" doc:"IANA time zone of the day boundaries; default UTC." jsonschema:"IANA timezone of the day boundaries, default UTC."`
	Conversion string `json:"conversion,omitempty" doc:"What converts: conversions (a visit reaching any active goal, default), goal:<id> (one goal, revenue = its value) or orders (ecommerce orders, revenue = order revenue)." jsonschema:"conversions (any active goal, default), goal:<id> (one goal from list_goals) or orders (ecommerce)."`
	Dimension  string `json:"dimension,omitempty" enum:"channel,custom_channel,referrer_host,search_engine,social_network,utm_source,utm_medium,utm_campaign,utm_term,utm_content,entry_page" doc:"What gets the credit; default channel." jsonschema:"Dimension that gets the credit: channel (default), custom_channel, referrer_host, search_engine, social_network, utm_source, utm_medium, utm_campaign, utm_term, utm_content or entry_page."`
	Model      string `json:"model,omitempty" enum:"last_non_direct,first_touch,linear,position_based,visit" doc:"Attribution model; default last_non_direct. visit: the converting visit only." jsonschema:"last_non_direct (default), first_touch, linear, position_based (40/20/40) or visit (converting visit only)."`
	Lookback   int    `json:"lookback_days,omitempty" enum:"30,90" doc:"Days before a conversion whose visits count; 30 (default) or 90." jsonschema:"Days before a conversion whose visits count: 30 (default) or 90."`
	Limit      int    `json:"limit,omitempty" doc:"Max rows, default 100, max 1000." jsonschema:"Max rows, default 100, max 1000."`
}

// AttributionRow is the credit of one dimension value.
type AttributionRow struct {
	Value       string  `json:"value"`
	Conversions float64 `json:"conversions" doc:"Credited conversions (fractions under linear and position_based), 2 decimals."`
	Revenue     float64 `json:"revenue" doc:"Credited revenue in the site currency, 2 decimals; 0 without revenue."`
}

// Attribution is the credited conversions of a period.
type Attribution struct {
	Model        string           `json:"model"`
	Dimension    string           `json:"dimension"`
	LookbackDays int              `json:"lookback_days"`
	Rows         []AttributionRow `json:"rows" nullable:"false" doc:"Most credited first."`
	Conversions  uint64           `json:"conversions" doc:"Converting visits in the period; the rows add up to it under every model."`
	Revenue      float64          `json:"revenue" doc:"Their revenue, 2 decimals."`
	HasRevenue   bool             `json:"has_revenue" doc:"Whether the conversion carries revenue (a goal with a value, orders)."`
	Identified   uint64           `json:"identified" doc:"Conversions of identified people (consented visitor id or user id), credited across their visits; the rest are cookieless and credited to the converting visit."`
	MultiVisit   uint64           `json:"multi_visit" doc:"Conversions with more than one visit in the lookback window."`
	Truncated    bool             `json:"truncated" doc:"More distinct visit paths than read (50000): the figures leave the rarest out."`
}

// AttributionFunc computes attribution over siteIDs of org orgID (Engine.Attribution); querylimit wraps it.
type AttributionFunc func(ctx context.Context, orgID uint32, siteIDs []uint32, q AttributionQuery) (*Attribution, error)

// attributionWeights returns each touch's share of one conversion under model; direct[i] tells whether touch i
// (oldest first, the converting visit last) came in direct. The shares add up to 1.
func attributionWeights(model string, direct []bool) []float64 {
	n := len(direct)
	w := make([]float64, n)
	if n == 0 {
		return w
	}
	switch model {
	case ModelFirstTouch:
		w[0] = 1
	case ModelLinear:
		for i := range w {
			w[i] = 1 / float64(n)
		}
	case ModelPositionBased:
		switch n {
		case 1:
			w[0] = 1
		case 2:
			w[0], w[1] = 0.5, 0.5
		default:
			w[0], w[n-1] = 0.4, 0.4
			for i := 1; i < n-1; i++ {
				w[i] = 0.2 / float64(n-2)
			}
		}
	case ModelLastNonDirect:
		i := n - 1
		for j := n - 1; j >= 0; j-- {
			if !direct[j] {
				i = j
				break
			}
		}
		w[i] = 1
	default: // ModelVisit
		w[n-1] = 1
	}
	return w
}

// Attribution credits the conversions of q's period on siteIDs (one website or app, or a group's members, of org
// orgID, already authorized) to the visits before them.
func (e *Engine) Attribution(ctx context.Context, orgID uint32, siteIDs []uint32, q AttributionQuery) (*Attribution, error) {
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, attributionMaxDays)
	if err != nil {
		return nil, err
	}
	if len(siteIDs) == 0 {
		return nil, invalid("site_ids must not be empty")
	}
	q.Model, q.Dimension, q.Conversion = cmp.Or(q.Model, ModelLastNonDirect), cmp.Or(q.Dimension, "channel"), cmp.Or(q.Conversion, goalConversions)
	q.Lookback, q.Limit = cmp.Or(q.Lookback, 30), cmp.Or(q.Limit, attributionDefaultRows)
	switch {
	case !slices.Contains([]string{ModelLastNonDirect, ModelFirstTouch, ModelLinear, ModelPositionBased, ModelVisit}, q.Model):
		return nil, invalid("model must be last_non_direct, first_touch, linear, position_based or visit")
	case !slices.Contains(attributionDims, q.Dimension):
		return nil, invalid("dimension must be one of %s", strings.Join(attributionDims, ", "))
	case q.Lookback != 30 && q.Lookback != 90:
		return nil, invalid("lookback_days must be 30 or 90")
	case q.Limit < 1 || q.Limit > attributionMaxRows:
		return nil, invalid("limit must be 1-%d", attributionMaxRows)
	}
	cat, err := e.rulesCatalog(ctx, orgID, e.catalogFor(orgID, Query{}), Query{Dimensions: []string{q.Dimension}})
	if err != nil {
		return nil, err
	}
	// Visits from the lookback before the period; actions up to a day after it, so a converting visit near the end is
	// read whole (as session mode reads visits).
	scope, scopeArgs := eventScope(orgID, siteIDs, start.AddDate(0, 0, -q.Lookback), end.Add(24*time.Hour))
	conv, rev, convArgs, hasRevenue, err := e.attributionConversion(ctx, orgID, siteIDs, q.Conversion, scope, scopeArgs)
	if err != nil {
		return nil, err
	}
	dim, _, _ := cat.dimension(q.Dimension)
	sql, args := attributionSQL(dim.column, cat.channelColumn(), conv, rev, scope, q.Lookback), slices.Concat(convArgs, scopeArgs, []any{start, end})

	out := &Attribution{Model: q.Model, Dimension: q.Dimension, LookbackDays: q.Lookback, Rows: []AttributionRow{}, HasRevenue: hasRevenue}
	credit := map[string]*AttributionRow{}
	var revenue float64
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	paths := 0
	err = e.scanRows(ctx, sql, args, func(scan func(...any) error) error {
		var (
			vals  []string
			dirs  []uint8
			ident uint8
			n     uint64
			r     float64
		)
		if err := scan(&vals, &dirs, &ident, &n, &r); err != nil {
			return err
		}
		if paths++; paths > attributionMaxPaths || len(vals) != len(dirs) {
			out.Truncated = true
			return nil
		}
		out.Conversions += n
		revenue += r
		if ident == 1 {
			out.Identified += n
		}
		if len(vals) > 1 {
			out.MultiVisit += n
		}
		direct := make([]bool, len(dirs))
		for i, d := range dirs {
			direct[i] = d == 1
		}
		for i, w := range attributionWeights(q.Model, direct) {
			if w == 0 {
				continue
			}
			row := credit[vals[i]]
			if row == nil {
				row = &AttributionRow{Value: vals[i]}
				credit[vals[i]] = row
			}
			row.Conversions += w * float64(n)
			row.Revenue += w * r
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("attribution: %w", err)
	}
	for _, row := range credit {
		row.Conversions, row.Revenue = round2(row.Conversions), round2(row.Revenue)
		out.Rows = append(out.Rows, *row)
	}
	slices.SortFunc(out.Rows, func(a, b AttributionRow) int {
		return cmp.Or(cmp.Compare(b.Conversions, a.Conversions), cmp.Compare(b.Revenue, a.Revenue), cmp.Compare(a.Value, b.Value))
	})
	if len(out.Rows) > q.Limit {
		out.Rows = out.Rows[:q.Limit]
	}
	out.Revenue = round2(revenue)
	return out, nil
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// attributionConversion returns the condition of a converting action, the per-visit revenue expression (both
// trusted SQL; the condition's args are returned once per use, condition first) and whether revenue applies.
func (e *Engine) attributionConversion(ctx context.Context, orgID uint32, siteIDs []uint32, conversion, scope string, scopeArgs []any) (
	conv, rev string, args []any, hasRevenue bool, err error) {
	if conversion == "orders" {
		if err := e.oneCurrency(ctx, siteIDs); err != nil {
			return "", "", nil, false, err
		}
		return "type = 'order'", "toFloat64(sumIf(revenue, type = 'order'))", nil, true, nil
	}
	if conversion == goalConversions {
		cond, a, err := e.groupConversion(ctx, orgID, siteIDs, scope, scopeArgs) // journeys.go: any active goal
		if err != nil {
			return "", "", nil, false, err
		}
		return cmp.Or(cond, "0"), "toFloat64(0)", a, false, nil
	}
	num, ok := strings.CutPrefix(conversion, "goal:")
	id, perr := strconv.ParseInt(num, 10, 64)
	if !ok || perr != nil || id <= 0 {
		return "", "", nil, false, invalid("conversion must be conversions, goal:<id> or orders")
	}
	if e.goals == nil {
		return "", "", nil, false, invalid("unknown goal %d for these sites", id)
	}
	find := func(fresh bool) (sites.Goal, bool, error) {
		goals, err := e.goals.get(ctx, orgID, fresh)
		if err != nil {
			return sites.Goal{}, false, fmt.Errorf("load goals: %w", err)
		}
		i := slices.IndexFunc(goals, func(g sites.Goal) bool { return g.ID == id && slices.Contains(siteIDs, g.SiteID) })
		if i < 0 {
			return sites.Goal{}, false, nil
		}
		return goals[i], true, nil
	}
	g, found, err := find(false)
	if err == nil && !found { // created by another process within the cache ttl
		g, found, err = find(true)
	}
	switch {
	case err != nil:
		return "", "", nil, false, err
	case !found:
		return "", "", nil, false, invalid("unknown goal %d for these sites (see list_goals or GET /api/v1/sites/{id}/goals)", id)
	}
	cond, a := goalCondition(g, scope, scopeArgs)
	value := 0.0
	if g.Value != nil {
		value = *g.Value
	}
	spec := goalSpec{value: value}
	switch {
	case g.MatchType == sites.MatchManual || g.ValueMode == sites.ValueEvent:
		rev = "toFloat64(" + spec.trackedRevenue("("+cond+")") + ")"
		return cond, rev, slices.Concat(a, a), true, nil
	case g.Value != nil:
		// value comes from a numeric column, never from user text: safe to inline as a literal.
		rev = "if(countIf(" + cond + ") > 0, " + strconv.FormatFloat(value, 'f', -1, 64) + ", 0)"
		return cond, rev, slices.Concat(a, a), true, nil
	}
	return cond, "toFloat64(0)", a, false, nil
}

// oneCurrency rejects revenue summed across sites with different currencies.
func (e *Engine) oneCurrency(ctx context.Context, siteIDs []uint32) error {
	if e.sites == nil || len(siteIDs) < 2 {
		return nil
	}
	var curs []string
	for _, id := range siteIDs {
		if s, ok := e.sites.Lookup(ctx, id); ok && !slices.Contains(curs, s.Currency) {
			curs = append(curs, s.Currency)
		}
	}
	if len(curs) > 1 {
		slices.Sort(curs)
		return invalid("the websites and apps use different currencies (%s): attribute orders per website or app", strings.Join(curs, ", "))
	}
	return nil
}

// attributionSQL groups the period's conversions by their path of touches (dimension value, direct), oldest first,
// the converting visit last, and by whether the person is identified. Per visit (inner): the person's ids, start,
// dimension, direct, converted and revenue; per person: the visits sorted by start; per conversion in [?, ?): the
// visits of the lookback window up to it, the last attributionTouchCap of them. Bind order: conv (and rev) args,
// scope args, period start and end.
// ponytail: a person with more than attributionVisitCap visits in period + lookback keeps an arbitrary
// attributionVisitCap of them (bots and kiosks; real people stay far below). The touches are rebuilt from raw events
// of period + lookback (up to 182 days) per query; reading the non-converting visits from the visits table is the
// upgrade if attribution on very large sites hits the query timeout.
func attributionSQL(dim, channel, conv, rev, scope string, lookback int) string {
	return `SELECT vals, dirs, ident, count() AS n, sum(rev) AS r FROM (
 SELECT arraySlice(t, greatest(1, length(t) - ` + strconv.Itoa(attributionTouchCap-1) + `)) AS p, arrayMap(x -> x.2, p) AS vals, arrayMap(x -> x.3, p) AS dirs, ident, rev FROM (
  SELECT arrayFilter(x -> x.1 <= c.1 AND x.1 >= c.1 - toIntervalDay(` + strconv.Itoa(lookback) + `), v) AS t, ident, c.5 AS rev FROM (
   SELECT toUInt8(NOT startsWith(person, 's')) AS ident,
    arraySort(x -> x.1, groupArray(` + strconv.Itoa(attributionVisitCap) + `)((st, dim, direct, conv, rev))) AS v
   FROM (
    SELECT st, dim, direct, conv, rev, multiIf(uid != '', concat('u', uid), cons > 0 AND vuid != '', concat('u', vuid),
     cons > 0, concat('v', toString(vid)), concat('s', toString(session_id))) AS person
    FROM (
     SELECT *, max(if(cons > 0, uid, '')) OVER (PARTITION BY vid) AS vuid FROM (
      SELECT session_id, any(visitor_id) AS vid, max(consent) AS cons, anyIf(user_id, user_id != '') AS uid, min(ts) AS st,
       toString(any(` + dim + `)) AS dim, toUInt8(any(` + channel + `) = 'direct') AS direct,
       countIf(` + conv + `) > 0 AS conv, toFloat64(` + rev + `) AS rev
      FROM events WHERE ` + scope + ` GROUP BY session_id
     )
    )
   )
   GROUP BY person
  ) ARRAY JOIN arrayFilter(x -> x.4 AND x.1 >= ? AND x.1 < ?, v) AS c
 )
)
GROUP BY vals, dirs, ident ORDER BY n DESC, r DESC LIMIT ` + strconv.Itoa(attributionMaxPaths+1)
}
