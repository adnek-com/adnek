package semantic

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/adnek-com/adnek/internal/sites"
)

// Site groups: reports over a group's members (site_id IN …, the roll-up scope) that
// join rows by visitor_id across sites. Members share visitor ids only through the group's mechanisms, so these
// queries never re-identify anyone: they count ids that the collector already made equal.

// Journey limits.
const (
	journeysMaxDays        = 92
	defaultAssistDays      = 7
	maxAssistDays          = 30
	maxGroupFunnelSteps    = 10
	journeyVisitsPerPerson = 1000 // visits per person kept for the flows (ponytail: first 1000 seen)
)

// JourneysQuery asks for the journeys across a group's sites.
type JourneysQuery struct {
	From       string `json:"from" doc:"First day, YYYY-MM-DD, inclusive."`
	To         string `json:"to" doc:"Last day, YYYY-MM-DD, inclusive. Max range 92 days."`
	Timezone   string `json:"timezone,omitempty" doc:"IANA time zone of the day boundaries; default UTC."`
	WindowDays int    `json:"window_days,omitempty" doc:"Assisted conversions: how many days before a conversion a visit on another site counts; default 7, 1-30."`
}

// GroupSiteFigures are one member's figures in a group's journeys.
type GroupSiteFigures struct {
	SiteID      uint32 `json:"site_id"`
	Visitors    uint64 `json:"visitors" doc:"Distinct visitor ids on this site."`
	Conversions uint64 `json:"conversions" doc:"Visits on this site that reached one of its active goals."`
	Assisted    uint64 `json:"assisted" doc:"Of those, visits whose visitor had a visit on another member in the window before."`
}

// GroupFlow is the people who went from one member to another (consecutive visits of one person).
type GroupFlow struct {
	From   uint32 `json:"from"`
	To     uint32 `json:"to"`
	People uint64 `json:"people" doc:"Distinct visitors with a visit on to right after a visit on from."`
	Steps  uint64 `json:"steps" doc:"Such changes of site in total (a person can switch several times)."`
}

// GroupAssist is the conversions on one member assisted by visits on another.
type GroupAssist struct {
	From        uint32 `json:"from" doc:"The site visited first."`
	To          uint32 `json:"to" doc:"The site of the conversion."`
	Conversions uint64 `json:"conversions" doc:"Converting visits on to whose visitor had a visit on from in the window before."`
}

// GroupJourneys are the person-level figures of a site group.
type GroupJourneys struct {
	People       uint64             `json:"people" doc:"Distinct visitor ids across all members (deduplicated)."`
	SiteVisitors uint64             `json:"site_visitors" doc:"Sum of the members' visitors: people counted once per site."`
	MultiSite    uint64             `json:"multi_site" doc:"People seen on two or more members."`
	WindowDays   int                `json:"window_days"`
	Sites        []GroupSiteFigures `json:"sites" nullable:"false"`
	Flows        []GroupFlow        `json:"flows" nullable:"false" doc:"Changes of site per pair, most people first."`
	Assists      []GroupAssist      `json:"assists" nullable:"false" doc:"Assisted conversions per pair, most first."`
}

// GroupJourneysFunc computes a group's journeys (Engine.GroupJourneys); querylimit wraps it.
type GroupJourneysFunc func(ctx context.Context, orgID uint32, siteIDs []uint32, q JourneysQuery) (*GroupJourneys, error)

// GroupJourneys computes unique people, person flows and assisted conversions over siteIDs (one group's members of
// org orgID, already authorized).
func (e *Engine) GroupJourneys(ctx context.Context, orgID uint32, siteIDs []uint32, q JourneysQuery) (*GroupJourneys, error) {
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, journeysMaxDays)
	if err != nil {
		return nil, err
	}
	days := cmp.Or(q.WindowDays, defaultAssistDays)
	if days < 1 || days > maxAssistDays {
		return nil, invalid("window_days must be 1-%d", maxAssistDays)
	}
	if len(siteIDs) == 0 {
		return nil, invalid("a site group needs sites")
	}
	out := &GroupJourneys{WindowDays: days, Sites: []GroupSiteFigures{}, Flows: []GroupFlow{}, Assists: []GroupAssist{}}
	scope, args := eventScope(orgID, siteIDs, start, end)
	ctx, cancel := e.queryContext(ctx)
	defer cancel()

	if err := e.conn.QueryRow(ctx, `SELECT count(), countIf(n > 1) FROM (SELECT visitor_id, uniqExact(site_id) AS n FROM events WHERE `+
		scope+` GROUP BY visitor_id)`, args...).Scan(&out.People, &out.MultiSite); err != nil {
		return nil, fmt.Errorf("group people: %w", err)
	}
	bySite := map[uint32]*GroupSiteFigures{}
	for _, id := range siteIDs {
		bySite[id] = &GroupSiteFigures{SiteID: id}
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
		var f GroupFlow
		if err := scan(&f.From, &f.To, &f.People, &f.Steps); err != nil {
			return err
		}
		out.Flows = append(out.Flows, f)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("group flows: %w", err)
	}
	slices.SortFunc(out.Flows, func(a, b GroupFlow) int {
		return cmp.Or(cmp.Compare(b.People, a.People), cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})

	// Assisted conversions: converting visits (any active goal of a member) and the same person's visits on other
	// members up to window days before.
	wide, wideArgs := eventScope(orgID, siteIDs, start.Add(-time.Duration(days)*24*time.Hour), end)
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
			var a GroupAssist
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
		slices.SortFunc(out.Assists, func(a, b GroupAssist) int {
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

// GroupFunnelStep is one step of a cross-site funnel (sites.GroupFunnelStep, the type saved funnels store).
type GroupFunnelStep = sites.GroupFunnelStep

// GroupFunnelQuery asks for a cross-site funnel.
type GroupFunnelQuery struct {
	From       string            `json:"from" doc:"First day, YYYY-MM-DD, inclusive."`
	To         string            `json:"to" doc:"Last day, YYYY-MM-DD, inclusive. Max range 92 days."`
	Timezone   string            `json:"timezone,omitempty" doc:"IANA time zone of the day boundaries; default UTC."`
	WindowDays int               `json:"window_days,omitempty" doc:"All steps must happen within this many days of the first; default 7, 1-30."`
	Steps      []GroupFunnelStep `json:"steps" minItems:"2" maxItems:"10" nullable:"false"`
	// Compare is the comparison period of a saved funnel's run (runGroupFunnel), computed with the same call.
	Compare *FunnelPeriod `json:"-"`
}

// GroupFunnelFigures are a cross-site funnel's people per step in one period.
type GroupFunnelFigures struct {
	Steps []GroupFunnelStepResult `json:"steps" nullable:"false"`
}

// GroupFunnelResult is a cross-site funnel: people per step, in order.
type GroupFunnelResult struct {
	GroupFunnelFigures
	Previous *GroupFunnelFigures `json:"previous,omitempty" doc:"The comparison period (runGroupFunnel with compare)."`
}

// GroupFunnelStepResult is one step's figures.
type GroupFunnelStepResult struct {
	GroupFunnelStep
	People uint64  `json:"people" doc:"People who reached this step after all earlier ones, in order, within the window."`
	Rate   float64 `json:"rate" doc:"people / people of step 1, in percent (1 decimal)."`
}

// GroupFunnelFunc computes a cross-site funnel (Engine.GroupFunnel); querylimit wraps it.
type GroupFunnelFunc func(ctx context.Context, orgID uint32, siteIDs []uint32, q GroupFunnelQuery) (*GroupFunnelResult, error)

// CheckGroupFunnel validates a cross-site funnel against its group: 2-10 steps, a window of 1-30 days (0 = the
// default), each step on a member site, a goal step's goal a goal of that same site (goals: the org's goals,
// archived ones included), paths and labels within their limits. Errors wrap ErrInvalidQuery. Saving and running
// a funnel both use it.
func CheckGroupFunnel(steps []GroupFunnelStep, windowDays int, siteIDs []uint32, goals []sites.Goal) error {
	if windowDays < 0 || windowDays > sites.MaxGroupFunnelWin {
		return invalid("window_days must be 1-%d", sites.MaxGroupFunnelWin)
	}
	if len(steps) < 2 || len(steps) > maxGroupFunnelSteps {
		return invalid("a funnel needs 2-%d steps", maxGroupFunnelSteps)
	}
	for i, s := range steps {
		if !slices.Contains(siteIDs, s.SiteID) {
			return invalid("step %d: site %d is not in the group", i+1, s.SiteID)
		}
		if s.GoalID != 0 && !slices.ContainsFunc(goals, func(g sites.Goal) bool { return g.ID == s.GoalID && g.SiteID == s.SiteID }) {
			return invalid("step %d: unknown goal %d of site %d", i+1, s.GoalID, s.SiteID)
		}
		if len(s.Path) > sites.MaxGroupFunnelPath {
			return invalid("step %d: path too long", i+1)
		}
		if utf8.RuneCountInString(s.Label) > sites.MaxStepLabel {
			return invalid("step %d: label too long", i+1)
		}
	}
	return nil
}

// GroupFunnel counts the people of siteIDs (one group's members) who did the steps in order within the window,
// joined by visitor id across the sites (windowFunnel per visitor); with q.Compare also for that period.
func (e *Engine) GroupFunnel(ctx context.Context, orgID uint32, siteIDs []uint32, q GroupFunnelQuery) (*GroupFunnelResult, error) {
	var goals []sites.Goal
	if e.goals != nil && slices.ContainsFunc(q.Steps, func(s GroupFunnelStep) bool { return s.GoalID != 0 }) {
		var err error
		if goals, err = e.goals.get(ctx, orgID, true); err != nil {
			return nil, fmt.Errorf("load goals: %w", err)
		}
	}
	if err := CheckGroupFunnel(q.Steps, q.WindowDays, siteIDs, goals); err != nil {
		return nil, err
	}
	steps, err := e.groupFunnel(ctx, orgID, siteIDs, q, q.From, q.To, goals)
	if err != nil {
		return nil, err
	}
	out := &GroupFunnelResult{GroupFunnelFigures: GroupFunnelFigures{Steps: steps}}
	if q.Compare != nil {
		prev, err := e.groupFunnel(ctx, orgID, siteIDs, q, q.Compare.From, q.Compare.To, goals)
		if err != nil {
			return nil, err
		}
		out.Previous = &GroupFunnelFigures{Steps: prev}
	}
	return out, nil
}

// groupFunnel runs a checked cross-site funnel over from-to.
func (e *Engine) groupFunnel(ctx context.Context, orgID uint32, siteIDs []uint32, q GroupFunnelQuery, from, to string, goals []sites.Goal) ([]GroupFunnelStepResult, error) {
	start, end, _, _, err := parsePeriod(from, to, q.Timezone, journeysMaxDays)
	if err != nil {
		return nil, err
	}
	days := cmp.Or(q.WindowDays, defaultAssistDays)
	scope, scopeArgs := eventScope(orgID, siteIDs, start, end)
	conds := make([]string, len(q.Steps))
	var condArgs []any
	for i, s := range q.Steps {
		switch {
		case s.GoalID != 0:
			j := slices.IndexFunc(goals, func(g sites.Goal) bool { return g.ID == s.GoalID && g.SiteID == s.SiteID })
			c, a := goalCondition(goals[j], scope, scopeArgs) // CheckGroupFunnel found it
			conds[i], condArgs = c, append(condArgs, a...)
		case s.Path != "":
			conds[i], condArgs = "(site_id = ? AND type = 'pageview' AND startsWith(path, ?))", append(condArgs, s.SiteID, s.Path)
		default:
			conds[i], condArgs = "(site_id = ? AND type = 'pageview')", append(condArgs, s.SiteID)
		}
	}
	sql := `SELECT level, count() FROM (SELECT visitor_id, windowFunnel(` + strconv.Itoa(days*86400) + `)(toDateTime(ts), ` +
		strings.Join(conds, ", ") + `) AS level FROM events WHERE ` + scope + ` GROUP BY visitor_id) WHERE level > 0 GROUP BY level`
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	reached := make([]uint64, len(q.Steps)+1)
	if err := e.scanRows(ctx, sql, slices.Concat(condArgs, scopeArgs), func(scan func(...any) error) error {
		var level uint8
		var n uint64
		if err := scan(&level, &n); err != nil {
			return err
		}
		for k := 1; k <= int(level) && k < len(reached); k++ {
			reached[k] += n
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("group funnel: %w", err)
	}
	out := make([]GroupFunnelStepResult, len(q.Steps))
	for i, s := range q.Steps {
		r := GroupFunnelStepResult{GroupFunnelStep: s, People: reached[i+1]}
		if reached[1] > 0 {
			r.Rate = float64(reached[i+1]*1000/reached[1]) / 10
		}
		out[i] = r
	}
	return out, nil
}

// GroupFunnelHeadline is the headline of one saved cross-site funnel of a batch run (the group's funnel list).
type GroupFunnelHeadline struct {
	Entered    uint64  `json:"entered" doc:"People who reached step 1."`
	Completed  uint64  `json:"completed" doc:"People who reached the last step."`
	Conversion float64 `json:"conversion" doc:"completed / entered (0-1, 4 decimals)."`
	Error      string  `json:"error,omitempty" doc:"Why this funnel could not be computed (e.g. a step's site left the group); its figures are 0."`
}

// GroupFunnelBatchFunc computes headlines (Engine.GroupFunnelBatch); querylimit wraps it.
type GroupFunnelBatchFunc func(ctx context.Context, orgID uint32, siteIDs []uint32, qs []GroupFunnelQuery) ([]GroupFunnelHeadline, error)

// GroupFunnelBatch computes the headlines of up to FunnelBatchMax cross-site funnels of one group, one after the
// other. A funnel that cannot be computed (ErrInvalidQuery, e.g. a step's site left the group) gets Error; any
// other error fails the batch.
func (e *Engine) GroupFunnelBatch(ctx context.Context, orgID uint32, siteIDs []uint32, qs []GroupFunnelQuery) ([]GroupFunnelHeadline, error) {
	if len(qs) > FunnelBatchMax {
		return nil, invalid("at most %d funnels per batch", FunnelBatchMax)
	}
	out := make([]GroupFunnelHeadline, len(qs))
	if len(qs) > 0 { // a bad period fails the batch, not each funnel
		if _, _, _, _, err := parsePeriod(qs[0].From, qs[0].To, qs[0].Timezone, journeysMaxDays); err != nil {
			return nil, err
		}
	}
	// ponytail: sequential per funnel in one slot; one ClickHouse query if lists grow.
	for i, q := range qs {
		r, err := e.GroupFunnel(ctx, orgID, siteIDs, q)
		if errors.Is(err, ErrInvalidQuery) {
			out[i].Error = strings.TrimPrefix(err.Error(), ErrInvalidQuery.Error()+": ")
			continue
		}
		if err != nil {
			return nil, err
		}
		h := &out[i]
		h.Entered, h.Completed = r.Steps[0].People, r.Steps[len(r.Steps)-1].People
		if h.Entered > 0 {
			h.Conversion = math.Round(float64(h.Completed)/float64(h.Entered)*1e4) / 1e4
		}
	}
	return out, nil
}
