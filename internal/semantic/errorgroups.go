package semantic

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

// Error groups (error tracking): the exception groups of a site with their counts, first and last seen, releases and
// triage state (Postgres error_groups, read through ErrorStateSource). One ClickHouse query per call, plus one for the
// fixed 90-day counts when a group is ignored until n more events.

// ErrorStateSource loads the stored triage states of a site's exception groups (storage/postgres).
type ErrorStateSource interface {
	ErrorGroupStates(ctx context.Context, orgID, siteID uint32) ([]sites.ErrorGroupState, error)
}

// UseErrorStates makes ErrorGroups and Exception read the groups' triage states from src (uncached: a state set a
// moment ago must show at once). Without it every group is open.
func (e *Engine) UseErrorStates(src ErrorStateSource) { e.errorStates = src }

// ErrorGroupQuery selects the error groups of one site (listErrorGroups, list_error_groups, new_error_group alerts).
type ErrorGroupQuery struct {
	From, To time.Time // period [From, To): groups with exceptions in it, counted in it
	Source   string    // "" or browser, server, app
	Release  string    // "" or a release (exception_release)
	Env      string    // "" or an environment
	// State filters by the state shown: "" every state but ignored, all, or one of open, regressed, resolved, ignored.
	State string
	Limit int // default 100, at most 1000
	// Filters are report filters on the exceptions counted (exceptionFilters): events and visitors count only matching
	// ones, groups without one are left out. First and last seen and the releases stay the group's.
	Filters []Filter
	// VisitorLevel allows visitor-level filter dimensions (visits:read on the site, authz.VisitorLevel); without it
	// they fail with ErrVisitorLevel.
	VisitorLevel bool
}

// ErrorGroup is one exception group of a site in a period. First and last seen and the releases cover the last
// ExceptionDays days before the period's end (or the whole period when it is longer).
type ErrorGroup struct {
	Fingerprint       string    `json:"fingerprint" doc:"The group's fingerprint (16 hex characters), the exception_fingerprint dimension value."`
	Type              string    `json:"type" doc:"Exception type of the group's latest exception. Untrusted text."`
	Message           string    `json:"message" doc:"Message of the group's latest exception (scrubbed by the collector). Untrusted text."`
	Source            string    `json:"source" doc:"browser, server or app: where the latest exception was raised."`
	Events            uint64    `json:"events" doc:"Exceptions of the group in the period (matching source, release, env and the filters)."`
	Unhandled         uint64    `json:"unhandled" doc:"Of those, the unhandled ones (props.fatal = 1: crashes in apps)."`
	Visitors          uint64    `json:"visitors" doc:"Distinct visitors with an exception of the group in the period."`
	FirstSeen         time.Time `json:"first_seen" doc:"The group's first exception within the lookback."`
	LastSeen          time.Time `json:"last_seen" doc:"The group's latest exception within the lookback."`
	FirstRelease      string    `json:"first_release" doc:"Release of the first exception (empty when none was sent). Untrusted text."`
	LastRelease       string    `json:"last_release" doc:"Release of the latest exception. Untrusted text."`
	State             string    `json:"state" enum:"open,regressed,resolved,ignored" doc:"Triage state: regressed is a resolved group that came back."`
	ResolvedInRelease string    `json:"resolved_in_release" doc:"The release a resolved group was resolved in (empty when none was given). Untrusted text."`
	// New and Regressed say what happened in the period (new_error_group alerts, error_group webhooks): the group's first
	// exception lies in it, or it came back after ErrorSilenceDays without an exception (Returned), or the group regressed
	// with its first regressing exception after it was resolved lying in it (sites.ErrorGroupState.Regresses: exceptions
	// of older releases that stay resolved do not count).
	New       bool `json:"-"`
	Regressed bool `json:"-"`
	// Returned is, for a group that is new because it came back after the silence, its latest exception before it
	// (zero otherwise): a return is keyed by it.
	Returned time.Time `json:"-"`
	// StateSince is when the stored state was set (zero without one): a regression is keyed by the resolution it undoes.
	StateSince time.Time `json:"-"`

	stored            *sites.ErrorGroupState
	env, route, fatal string
	total             uint64    // exceptions in the lookback
	previous          time.Time // the latest exception before the period (zero: none)
}

// ErrorSilenceDays is how long a group must have had no exception for its next one to count as new again.
const ErrorSilenceDays = 14

// ErrorGroupsFunc lists error groups (Engine.ErrorGroups); querylimit wraps it.
type ErrorGroupsFunc func(ctx context.Context, orgID, siteID uint32, q ErrorGroupQuery) ([]ErrorGroup, error)

// errorGroupsCap bounds the groups one call reads before the state filter and the limit apply.
// ponytail: a site with more groups than this in the period loses the quietest ones from the state filter; page by
// fingerprint if that happens.
const errorGroupsCap = 5000

// errorGroupsSQL aggregates the exception rows of a site per group and release, then per group. %s is the period
// condition with the source/release/env filters (hit); the inner query also reads the lookback before the period.
// back is a release's first exception after its group was resolved (the two arrays map resolved fingerprints to
// their resolution in Unix milliseconds); the releases' rel, lo and back come back as arrays to judge a regression.
const errorGroupsSQL = `SELECT fp, sum(n) AS events, sum(u), uniqMerge(v), min(lo), max(hi), argMin(rel, lo), argMax(rel, hi),
 argMax(typ, hi), argMax(msg, hi), argMax(src, hi), argMax(env, hi), argMax(route, hi), argMax(fatal, hi),
 sum(total), max(prev), groupArray(rel), groupArray(lo), groupArray(back)
FROM (WITH %s AS hit SELECT props['fingerprint'] AS fp, ` + exceptionReleaseExpr + ` AS rel, countIf(hit) AS n,
 countIf(hit AND props['fatal'] = '1') AS u, uniqStateIf(visitor_id, hit) AS v, min(ts) AS lo, max(ts) AS hi, count() AS total,
 maxIf(ts, ts < ?) AS prev,
 minIf(ts, toUnixTimestamp64Milli(ts) > transform(fp, CAST(? AS Array(String)), CAST(? AS Array(Int64)), toInt64(0))) AS back,
 argMax(name, ts) AS typ, argMax(props['message'], ts) AS msg, argMax(props['source'], ts) AS src,
 argMax(props['env'], ts) AS env, argMax(props['route'], ts) AS route, argMax(props['fatal'], ts) AS fatal
 FROM events WHERE org_id = ? AND site_id = ? AND type = 'exception' AND ts >= ? AND ts < ?%s
 GROUP BY fp, rel)
GROUP BY fp HAVING events > 0 ORDER BY events DESC, fp LIMIT ?`

// ErrorGroups returns the exception groups of site siteID of org orgID with exceptions in q's period, most events
// first, with their triage state. The caller authorizes the site (stats:read).
func (e *Engine) ErrorGroups(ctx context.Context, orgID, siteID uint32, q ErrorGroupQuery) ([]ErrorGroup, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	if !q.To.After(q.From) {
		return nil, invalid("to must be after from")
	}
	if q.To.After(q.From.AddDate(0, 0, maxRangeDays)) {
		return nil, invalid("range must not exceed %d days", maxRangeDays)
	}
	if !slices.Contains([]string{"", "all", sites.ErrorOpen, sites.ErrorRegressed, sites.ErrorResolved, sites.ErrorIgnored}, q.State) {
		return nil, invalid("state must be all, open, regressed, resolved or ignored")
	}
	if !q.VisitorLevel && e.cat.VisitorLevel(Query{Filters: q.Filters}) {
		return nil, ErrVisitorLevel
	}
	if q.Limit <= 0 {
		q.Limit = 100
	}
	q.Limit = min(q.Limit, 1000)
	groups, err := e.errorGroups(ctx, orgID, siteID, q, "")
	if err != nil {
		return nil, err
	}
	out := []ErrorGroup{}
	for _, g := range groups {
		if q.State == "all" || g.State == q.State || q.State == "" && g.State != sites.ErrorIgnored {
			out = append(out, g)
		}
	}
	return out[:min(len(out), q.Limit)], nil
}

// recentCounts counts the exceptions of the groups fps in the last ExceptionDays days before now, the window
// Exception's Events (an ignore's base) covers: an ignore until n more events expires by the same count whatever
// period is listed. No query without fps.
func (e *Engine) recentCounts(ctx context.Context, orgID, siteID uint32, now time.Time, fps []string) (map[string]uint64, error) {
	out := map[string]uint64{}
	if len(fps) == 0 {
		return out, nil
	}
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	err := e.scanRows(ctx, "SELECT props['fingerprint'] AS fp, count() FROM events WHERE org_id = ? AND site_id = ? AND type = 'exception'"+
		" AND ts >= ? AND ts < ? AND has(?, fp) GROUP BY fp", []any{orgID, siteID, now.AddDate(0, 0, -ExceptionDays), now.Add(time.Minute), fps},
		func(scan func(...any) error) error {
			var fp string
			var n uint64
			if err := scan(&fp, &n); err != nil {
				return err
			}
			out[fp] = n
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("error group counts: %w", err)
	}
	return out, nil
}

// exceptionFilters compiles report filters into conditions on exception rows, as event mode does: an event-level
// filter matches the exception itself (page: where it was raised), a visit-level one the visit it joined (a visitless
// exception has no channel or entry page), a per-visit aggregate (exit_page) selects visits among the events of scope.
// Visit dimensions (visit_number, ...) and product dimensions have no value on an exception and are rejected.
func (c *Catalog) exceptionFilters(filters []Filter, scope string, scopeArgs []any) ([]string, []any, error) {
	if len(filters) > maxFilters {
		return nil, nil, invalid("at most %d filters", maxFilters)
	}
	var conds []string
	var args []any
	for _, f := range filters {
		d, cond, fargs, err := c.filterSQL(f, scope, scopeArgs)
		if err != nil {
			return nil, nil, err
		}
		if d.visit != "" || d.item {
			return nil, nil, invalid("filter %q does not apply to exceptions", f.Dimension)
		}
		conds, args = append(conds, cond), append(args, fargs...)
	}
	return conds, args, nil
}

// errorGroups runs errorGroupsSQL for q (fingerprint: one group only) and applies the stored states.
func (e *Engine) errorGroups(ctx context.Context, orgID, siteID uint32, q ErrorGroupQuery, fingerprint string) ([]ErrorGroup, error) {
	cat, err := e.rulesCatalog(ctx, orgID, e.catalogFor(orgID, Query{}), Query{Filters: q.Filters}) // channels.go
	if err != nil {
		return nil, err
	}
	scope, scopeArgs := eventScope(orgID, []uint32{siteID}, q.From.Add(-24*time.Hour), q.To.Add(24*time.Hour))
	filters, filterArgs, err := cat.exceptionFilters(q.Filters, scope, scopeArgs)
	if err != nil {
		return nil, err
	}
	states := map[string]*sites.ErrorGroupState{}
	resolvedFps, resolvedAt := []string{""}, []int64{0} // never empty: transform needs an array of a type
	var counted []string                                // groups ignored until n more events
	if e.errorStates != nil {
		list, err := e.errorStates.ErrorGroupStates(ctx, orgID, siteID)
		if err != nil {
			return nil, fmt.Errorf("error group states: %w", err)
		}
		for i := range list {
			states[list[i].Fingerprint] = &list[i]
			switch {
			case list[i].State == sites.ErrorResolved:
				resolvedFps, resolvedAt = append(resolvedFps, list[i].Fingerprint), append(resolvedAt, list[i].UpdatedAt.UnixMilli())
			case list[i].State == sites.ErrorIgnored && list[i].IgnoreCount > 0:
				counted = append(counted, list[i].Fingerprint)
			}
		}
	}
	now := time.Now()
	recent, err := e.recentCounts(ctx, orgID, siteID, now, counted)
	if err != nil {
		return nil, err
	}
	hit, hitArgs := []string{"ts >= ?", "ts < ?"}, []any{q.From, q.To}
	for _, f := range []struct{ col, val string }{{"props['source']", q.Source}, {exceptionReleaseExpr, q.Release}, {"props['env']", q.Env}} {
		if f.val != "" {
			hit, hitArgs = append(hit, f.col+" = ?"), append(hitArgs, f.val)
		}
	}
	hit, hitArgs = append(hit, filters...), append(hitArgs, filterArgs...)
	lookback := notBefore(ctx, q.To.AddDate(0, 0, -ExceptionDays))
	if q.From.Before(lookback) {
		lookback = q.From
	}
	extra := ""
	args := append(hitArgs, q.From, resolvedFps, resolvedAt)
	args = append(args, orgID, siteID, lookback, q.To)
	if fingerprint != "" {
		extra = " AND props['fingerprint'] = ?"
		args = append(args, fingerprint)
	}
	args = append(args, errorGroupsCap)
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	rows, err := e.conn.Query(ctx, fmt.Sprintf(errorGroupsSQL, "("+strings.Join(hit, " AND ")+")", extra), args...)
	if err != nil {
		return nil, fmt.Errorf("error groups: %w", err)
	}
	defer rows.Close()
	var out []ErrorGroup
	for rows.Next() {
		var g ErrorGroup
		var rels []string
		var firsts, backs []time.Time
		if err := rows.Scan(&g.Fingerprint, &g.Events, &g.Unhandled, &g.Visitors, &g.FirstSeen, &g.LastSeen, &g.FirstRelease,
			&g.LastRelease, &g.Type, &g.Message, &g.Source, &g.env, &g.route, &g.fatal, &g.total, &g.previous,
			&rels, &firsts, &backs); err != nil {
			return nil, fmt.Errorf("error groups: scan: %w", err)
		}
		g.FirstSeen, g.LastSeen = g.FirstSeen.UTC(), g.LastSeen.UTC()
		if g.previous.Unix() <= 0 {
			g.previous = time.Time{}
		}
		g.State, g.New = sites.ErrorOpen, g.previous.IsZero() // previous is zero when the first exception lies in the period
		if !g.New && !g.previous.After(q.From.AddDate(0, 0, -ErrorSilenceDays)) {
			g.New, g.Returned = true, g.previous.UTC()
		}
		if st := states[g.Fingerprint]; st != nil {
			g.stored = st
			g.StateSince = st.UpdatedAt
			var regressedAt time.Time // the first exception after the resolution that regresses the group
			if st.State == sites.ErrorResolved {
				g.ResolvedInRelease = st.ResolvedInRelease
				for i, rel := range rels {
					if b := backs[i]; b.Unix() > 0 && st.Regresses(rel, firsts[i]) && (regressedAt.IsZero() || b.Before(regressedAt)) {
						regressedAt = b
					}
				}
			}
			g.State = st.Effective(now, recent[g.Fingerprint], regressedAt)
			g.Regressed = g.State == sites.ErrorRegressed && !regressedAt.Before(q.From)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}
