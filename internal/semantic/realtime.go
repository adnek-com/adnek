package semantic

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Realtime windows. "Now" is the last 5 minutes; the chart and the feed cover the last 30.
const (
	RealtimeNow      = 5 * time.Minute
	RealtimeMinutes  = 30
	realtimeTopLimit = 10
	// RealtimeFeedSize is the number of latest actions in a snapshot's feed.
	RealtimeFeedSize = 20
)

// RealtimeMinute is the pageview count of one minute.
type RealtimeMinute struct {
	Minute    time.Time `json:"minute" doc:"Start of the minute (UTC)."`
	Pageviews uint64    `json:"pageviews"`
}

// RealtimeRow is one row of a top list.
type RealtimeRow struct {
	Value    string `json:"value" doc:"Page path, channel id or country code (ISO 3166-1 alpha-2); an empty channel means Direct / none, an empty country Unknown."`
	Visitors uint64 `json:"visitors" doc:"Distinct visitors in the last 5 minutes."`
}

// realtimeFeedTypes are the action types of the feed, the enum of RealtimeAction.Type. Other types (product views,
// carts, orders, site searches, exceptions) are left out: clients render exactly these four.
const realtimeFeedTypes = `('pageview', 'event', 'outlink', 'download')`

// RealtimeAction is one recent action. Privacy: it carries no visitor or session id, IP or user agent.
// ponytail: a visitor-level feed (actions grouped per visit) needs visits:read and comes with the visits log.
type RealtimeAction struct {
	TS         time.Time `json:"ts"`
	Type       string    `json:"type" enum:"pageview,event,outlink,download"`
	Path       string    `json:"path"`
	Title      string    `json:"title"`
	EventName  string    `json:"event_name" doc:"Custom event name; empty for other types."`
	Country    string    `json:"country" doc:"ISO 3166-1 alpha-2; empty if unknown."`
	DeviceType string    `json:"device_type"`
	Channel    string    `json:"channel" doc:"Channel of the visit; empty means Direct / none."`
}

// Realtime is a live snapshot of one site.
type Realtime struct {
	GeneratedAt  time.Time        `json:"generated_at" doc:"When the snapshot was computed."`
	LastEventAt  *time.Time       `json:"last_event_at" doc:"Latest event in the last 30 minutes; null if none."`
	VisitorsNow  uint64           `json:"visitors_now" doc:"Distinct visitors in the last 5 minutes."`
	VisitsNow    uint64           `json:"visits_now" doc:"Distinct visits with an action in the last 5 minutes."`
	Minutes      []RealtimeMinute `json:"minutes" nullable:"false" doc:"Pageviews per minute for the last 30 minutes, oldest first, zero-filled; the last entry is the current, incomplete minute."`
	TopPages     []RealtimeRow    `json:"top_pages" nullable:"false" doc:"Top 10 page paths by visitors in the last 5 minutes."`
	TopChannels  []RealtimeRow    `json:"top_channels" nullable:"false" doc:"Top 10 channels by visitors in the last 5 minutes."`
	TopCountries []RealtimeRow    `json:"top_countries" nullable:"false" doc:"Top 10 countries by visitors in the last 5 minutes."`
	Feed         []RealtimeAction `json:"feed" nullable:"false" doc:"The latest 20 pageviews, events, outlinks and downloads of the last 30 minutes, newest first. Orders, searches and errors are not listed; last_event_at counts every type."`
}

// Realtime computes the live snapshot of site siteID (org orgID) at now. All SQL is fixed; values are bound.
func (e *Engine) Realtime(ctx context.Context, orgID, siteID uint32, now time.Time) (*Realtime, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	ctx, cancel := e.queryContext(ctx) // timeout and memory caps of every report query
	defer cancel()
	now = now.UTC()
	end := now.Truncate(time.Minute).Add(time.Minute) // end of the current minute
	since, recent := end.Add(-RealtimeMinutes*time.Minute), now.Add(-RealtimeNow)
	// FINAL: queue redeliveries must not double-count pageviews or the feed.
	const scope = " FROM events FINAL WHERE org_id = ? AND site_id = ? AND ts >= ?"
	out := &Realtime{GeneratedAt: now}

	var n uint64
	var last time.Time
	if err := e.conn.QueryRow(ctx, "SELECT uniqIf(visitor_id, ts >= ? AND "+linked+"), uniqIf(session_id, ts >= ? AND "+linked+"), count(), max(ts)"+scope,
		recent, recent, orgID, siteID, since).Scan(&out.VisitorsNow, &out.VisitsNow, &n, &last); err != nil {
		return nil, fmt.Errorf("realtime summary: %w", err)
	}
	if n > 0 {
		last = last.UTC()
		out.LastEventAt = &last
	}

	counts := map[int64]uint64{}
	if err := e.scanRealtime(ctx, func(scan func(...any) error) error {
		var m time.Time
		var c uint64
		if err := scan(&m, &c); err != nil {
			return err
		}
		counts[m.Unix()] = c
		return nil
	}, "SELECT toStartOfMinute(ts) AS m, countIf(type = 'pageview')"+scope+" GROUP BY m", orgID, siteID, since); err != nil {
		return nil, fmt.Errorf("realtime minutes: %w", err)
	}
	out.Minutes = fillMinutes(end, counts)

	top := func(sql string, dst *[]RealtimeRow) error {
		*dst = []RealtimeRow{}
		return e.scanRealtime(ctx, func(scan func(...any) error) error {
			var r RealtimeRow
			if err := scan(&r.Value, &r.Visitors); err != nil {
				return err
			}
			*dst = append(*dst, r)
			return nil
		}, sql, orgID, siteID, recent, realtimeTopLimit)
	}
	if err := top("SELECT path AS d, uniq(visitor_id) AS v"+scope+" AND type = 'pageview' GROUP BY d ORDER BY v DESC, d LIMIT ?", &out.TopPages); err != nil {
		return nil, fmt.Errorf("realtime pages: %w", err)
	}
	if err := top("SELECT "+channelStored+" AS d, uniq(visitor_id) AS v"+scope+" AND "+linked+" GROUP BY d ORDER BY v DESC, d LIMIT ?", &out.TopChannels); err != nil {
		return nil, fmt.Errorf("realtime channels: %w", err)
	}
	if err := top("SELECT country AS d, uniq(visitor_id) AS v"+scope+" AND "+linked+" GROUP BY d ORDER BY v DESC, d LIMIT ?", &out.TopCountries); err != nil {
		return nil, fmt.Errorf("realtime countries: %w", err)
	}

	out.Feed = []RealtimeAction{}
	if err := e.scanRealtime(ctx, func(scan func(...any) error) error {
		var a RealtimeAction
		if err := scan(&a.TS, &a.Type, &a.Path, &a.Title, &a.EventName, &a.Country, &a.DeviceType, &a.Channel); err != nil {
			return err
		}
		a.TS = a.TS.UTC()
		out.Feed = append(out.Feed, a)
		return nil
	}, "SELECT ts, type, path, title, name, country, device_type, "+channelStored+scope+
		" AND type IN "+realtimeFeedTypes+" ORDER BY ts DESC, event_id LIMIT ?",
		orgID, siteID, since, RealtimeFeedSize); err != nil {
		return nil, fmt.Errorf("realtime feed: %w", err)
	}
	return out, nil
}

func (e *Engine) scanRealtime(ctx context.Context, row func(scan func(...any) error) error, sql string, args ...any) error {
	rows, err := e.conn.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := row(rows.Scan); err != nil {
			return err
		}
	}
	return rows.Err()
}

// fillMinutes returns the RealtimeMinutes minutes before end (oldest first) with counts keyed by Unix
// seconds; minutes without pageviews are 0, counts outside the window are dropped.
func fillMinutes(end time.Time, counts map[int64]uint64) []RealtimeMinute {
	out := make([]RealtimeMinute, RealtimeMinutes)
	for i := range out {
		m := end.Add(time.Duration(i-RealtimeMinutes) * time.Minute)
		out[i] = RealtimeMinute{Minute: m, Pageviews: counts[m.Unix()]}
	}
	return out
}

// RealtimeFunc computes a snapshot (Engine.Realtime).
type RealtimeFunc func(ctx context.Context, orgID, siteID uint32, now time.Time) (*Realtime, error)

// RealtimeCache shares one snapshot per site between all callers (SSE streams, REST, MCP), so any number
// of viewers of a site cause at most one snapshot query per ttl on this process.
// ponytail: per process; with several API replicas each queries once per ttl. Fan out via NATS if that matters.
type RealtimeCache struct {
	fetch RealtimeFunc
	ttl   time.Duration
	now   func() time.Time

	mu    sync.Mutex
	sites map[[2]uint32]*realtimeEntry
	swept time.Time
}

type realtimeEntry struct {
	used time.Time // guarded by RealtimeCache.mu

	mu   sync.Mutex // held while fetching, so concurrent callers wait for one query
	at   time.Time
	snap *Realtime
	err  error
}

// NewRealtimeCache caches fetch results per site for ttl. Errors are cached too, so an outage costs one
// query per ttl, not one per viewer.
func NewRealtimeCache(fetch RealtimeFunc, ttl time.Duration) *RealtimeCache {
	return &RealtimeCache{fetch: fetch, ttl: ttl, now: time.Now, sites: map[[2]uint32]*realtimeEntry{}}
}

// Realtime returns the cached snapshot of the site, computing it if it is older than the ttl.
// The returned snapshot is shared: callers must not modify it.
func (c *RealtimeCache) Realtime(ctx context.Context, orgID, siteID uint32) (*Realtime, error) {
	now := c.now()
	c.mu.Lock()
	if now.Sub(c.swept) > time.Minute { // drop sites nobody watched for a minute
		for k, e := range c.sites {
			if now.Sub(e.used) > time.Minute {
				delete(c.sites, k)
			}
		}
		c.swept = now
	}
	key := [2]uint32{orgID, siteID}
	e := c.sites[key]
	if e == nil {
		e = &realtimeEntry{}
		c.sites[key] = e
	}
	e.used = now
	c.mu.Unlock()

	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.at.IsZero() && now.Sub(e.at) < c.ttl {
		return e.snap, e.err
	}
	// The snapshot is shared, so it is computed without this caller's query limits and cost (an MCP connection's byte
	// budget would otherwise fail it for every viewer); only the caller's cancellation is kept.
	shared := context.WithValue(context.WithValue(ctx, limitsKey{}, nil), costKey{}, nil)
	snap, err := c.fetch(shared, orgID, siteID, now)
	if err != nil && ctx.Err() != nil {
		return nil, err // this caller went away; the next one retries
	}
	e.at, e.snap, e.err = now, snap, err
	return snap, err
}
