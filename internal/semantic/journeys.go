package semantic

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Journeys: person-level reports over a group's members (site_id IN …) that
// join rows by visitor_id across sites. Sites share visitor ids only through the org's cross-site visitors, so these
// queries never re-identify anyone: they count ids that the collector already made equal.

// Journey limits.
const (
	journeysMaxDays        = 92
	defaultAssistDays      = 7
	maxAssistDays          = 30
	journeyVisitsPerPerson = 1000 // visits per person kept for the flows (ponytail: first 1000 seen)
)

// JourneysQuery asks for the journeys across a group's websites and apps.
type JourneysQuery struct {
	From       string `json:"from" doc:"First day, YYYY-MM-DD, inclusive."`
	To         string `json:"to" doc:"Last day, YYYY-MM-DD, inclusive. Max range 92 days."`
	Timezone   string `json:"timezone,omitempty" doc:"IANA time zone of the day boundaries; default UTC."`
	WindowDays int    `json:"window_days,omitempty" doc:"Assisted conversions: how many days before a conversion a visit on another site counts; default 7, 1-30."`
}

// JourneySite are one member's figures in a group's journeys.
type JourneySite struct {
	SiteID      uint32 `json:"site_id"`
	Visitors    uint64 `json:"visitors" doc:"Distinct visitor ids on this site."`
	Conversions uint64 `json:"conversions" doc:"Visits on this site that reached one of its active goals."`
	Assisted    uint64 `json:"assisted" doc:"Of those, visits whose visitor had a visit on another member in the window before."`
}

// JourneyFlow is the people who went from one member to another (consecutive visits of one person).
type JourneyFlow struct {
	From   uint32 `json:"from"`
	To     uint32 `json:"to"`
	People uint64 `json:"people" doc:"Distinct visitors with a visit on to right after a visit on from."`
	Steps  uint64 `json:"steps" doc:"Such changes of site in total (a person can switch several times)."`
}

// JourneyAssist is the conversions on one member assisted by visits on another.
type JourneyAssist struct {
	From        uint32 `json:"from" doc:"The site visited first."`
	To          uint32 `json:"to" doc:"The site of the conversion."`
	Conversions uint64 `json:"conversions" doc:"Converting visits on to whose visitor had a visit on from in the window before."`
}

// Journeys are the person-level figures of a group.
type Journeys struct {
	People       uint64          `json:"people" doc:"Distinct visitor ids across all members (deduplicated)."`
	SiteVisitors uint64          `json:"site_visitors" doc:"Sum of the members' visitors: people counted once per site."`
	MultiSite    uint64          `json:"multi_site" doc:"People seen on two or more members."`
	WindowDays   int             `json:"window_days"`
	Sites        []JourneySite   `json:"sites" nullable:"false"`
	Flows        []JourneyFlow   `json:"flows" nullable:"false" doc:"Changes of site per pair, most people first."`
	Assists      []JourneyAssist `json:"assists" nullable:"false" doc:"Assisted conversions per pair, most first."`
	// CrossSite is set by the API: whether the org shares visitor identity (sites.CrossSiteVisitors.Any).
	CrossSite bool `json:"cross_site" doc:"Whether the organization recognizes visitors across websites and apps (any cross-site visitors mechanism on). Off: visitor ids are per website or app, so people are counted once per site and flows only appear where ids already match (e.g. consented cross-domain links)."`
}

// JourneysFunc computes a group's journeys (Engine.Journeys); querylimit wraps it.
type JourneysFunc func(ctx context.Context, orgID uint32, siteIDs []uint32, q JourneysQuery) (*Journeys, error)

// Journeys computes unique people, person flows and assisted conversions over siteIDs (one group's members of
// org orgID, already authorized).
func (e *Engine) Journeys(ctx context.Context, orgID uint32, siteIDs []uint32, q JourneysQuery) (*Journeys, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, journeysMaxDays)
	if err != nil {
		return nil, err
	}
	days := cmp.Or(q.WindowDays, defaultAssistDays)
	if days < 1 || days > maxAssistDays {
		return nil, invalid("window_days must be 1-%d", maxAssistDays)
	}
	if len(siteIDs) == 0 {
		return nil, invalid("a group needs websites or apps")
	}
	out := &Journeys{WindowDays: days, Sites: []JourneySite{}, Flows: []JourneyFlow{}, Assists: []JourneyAssist{}}
	scope, args := eventScope(orgID, siteIDs, start, end)
	scope += " AND " + linked // a visitless exception is no visit of a person
	ctx, cancel := e.queryContext(ctx)
	defer cancel()

	if err := e.conn.QueryRow(ctx, `SELECT count(), countIf(n > 1) FROM (SELECT visitor_id, uniqExact(site_id) AS n FROM events WHERE `+
		scope+` GROUP BY visitor_id)`, args...).Scan(&out.People, &out.MultiSite); err != nil {
		return nil, fmt.Errorf("group people: %w", err)
	}
	bySite := map[uint32]*JourneySite{}
	for _, id := range siteIDs {
		bySite[id] = &JourneySite{SiteID: id}
	}
	if err := e.scanRows(ctx, `SELECT site_id, uniqExact(visitor_id) FROM events WHERE `+scope+` GROUP BY site_id`, args, func(scan func(...any) error) error {
		var id uint32
		var n uint64
		if err := scan(&id, &n); err != nil {
			return err
		}
		if f := bySite[id]; f != nil {
			f.Visitors = n
			out.SiteVisitors += n
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("group visitors: %w", err)
	}

	flows := `SELECT p.1 AS a, p.2 AS b, uniqExact(visitor_id), count() FROM (
 SELECT visitor_id, arrayMap(x -> x.2, arraySort(x -> x.1, groupArray(` + strconv.Itoa(journeyVisitsPerPerson) + `)((start, sid)))) AS seq
 FROM (SELECT visitor_id, session_id, any(site_id) AS sid, min(ts) AS start FROM events WHERE ` + scope + ` GROUP BY visitor_id, session_id)
 GROUP BY visitor_id HAVING uniqExact(sid) > 1
) ARRAY JOIN arrayFilter(p -> p.1 != p.2, arrayZip(arrayPopBack(seq), arrayPopFront(seq))) AS p
GROUP BY a, b`
	if err := e.scanRows(ctx, flows, args, func(scan func(...any) error) error {
		var f JourneyFlow
		if err := scan(&f.From, &f.To, &f.People, &f.Steps); err != nil {
			return err
		}
		out.Flows = append(out.Flows, f)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("group flows: %w", err)
	}
	slices.SortFunc(out.Flows, func(a, b JourneyFlow) int {
		return cmp.Or(cmp.Compare(b.People, a.People), cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})

	// Assisted conversions: converting visits (any active goal of a member) and the same person's visits on other
	// members up to window days before.
	wide, wideArgs := eventScope(orgID, siteIDs, start.Add(-time.Duration(days)*24*time.Hour), end)
	wide += " AND " + linked
	conv, convArgs, err := e.groupConversion(ctx, orgID, siteIDs, wide, wideArgs)
	if err != nil {
		return nil, err
	}
	if conv != "" {
		if err := e.scanRows(ctx, `SELECT site_id, uniqExact(session_id) FROM events WHERE `+scope+` AND (`+conv+`) GROUP BY site_id`,
			slices.Concat(args, convArgs), func(scan func(...any) error) error {
				var id uint32
				var n uint64
				if err := scan(&id, &n); err != nil {
					return err
				}
				if f := bySite[id]; f != nil {
					f.Conversions = n
				}
				return nil
			}); err != nil {
			return nil, fmt.Errorf("group conversions: %w", err)
		}
		assists := `SELECT a.sid AS a_site, c.sid AS c_site, uniqExact(c.session_id) FROM
 (SELECT visitor_id, session_id, any(site_id) AS sid, min(ts) AS cts FROM events WHERE ` + scope + ` AND (` + conv + `) GROUP BY visitor_id, session_id) AS c
 INNER JOIN (SELECT visitor_id, session_id, any(site_id) AS sid, min(ts) AS vts FROM events WHERE ` + wide + ` GROUP BY visitor_id, session_id) AS a
 ON a.visitor_id = c.visitor_id
WHERE a.sid != c.sid AND a.vts < c.cts AND a.vts >= c.cts - toIntervalDay(` + strconv.Itoa(days) + `)
GROUP BY GROUPING SETS ((a_site, c_site), (c_site))`
		if err := e.scanRows(ctx, assists, slices.Concat(args, convArgs, wideArgs), func(scan func(...any) error) error {
			var a JourneyAssist
			if err := scan(&a.From, &a.To, &a.Conversions); err != nil {
				return err
			}
			if a.From == 0 { // the (c_site) set: converting visits with an assist from any other member
				if f := bySite[a.To]; f != nil {
					f.Assisted = a.Conversions
				}
				return nil
			}
			out.Assists = append(out.Assists, a)
			return nil
		}); err != nil {
			return nil, fmt.Errorf("group assists: %w", err)
		}
		slices.SortFunc(out.Assists, func(a, b JourneyAssist) int {
			return cmp.Or(cmp.Compare(b.Conversions, a.Conversions), cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
		})
	}
	for _, id := range siteIDs {
		out.Sites = append(out.Sites, *bySite[id])
	}
	return out, nil
}

// groupConversion is the condition of one converting action on any active goal of siteIDs ("" without goals).
func (e *Engine) groupConversion(ctx context.Context, orgID uint32, siteIDs []uint32, scope string, scopeArgs []any) (string, []any, error) {
	if e.goals == nil {
		return "", nil, nil
	}
	goals, err := e.goals.get(ctx, orgID, false)
	if err != nil {
		return "", nil, fmt.Errorf("load goals: %w", err)
	}
	var conds []string
	var args []any
	for _, g := range goals {
		if !g.Archived && slices.Contains(siteIDs, g.SiteID) {
			c, a := goalCondition(g, scope, scopeArgs)
			conds, args = append(conds, c), append(args, a...)
		}
	}
	return strings.Join(conds, " OR "), args, nil
}

// scanRows runs sql and calls each for every row.
func (e *Engine) scanRows(ctx context.Context, sql string, args []any, each func(scan func(...any) error) error) error {
	rows, err := e.conn.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := each(rows.Scan); err != nil {
			return err
		}
	}
	return rows.Err()
}
