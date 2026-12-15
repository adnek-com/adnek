package semantic

// Bot and AI traffic reports (docs/tracking/bots-and-ai.md).
//
// Bots reads bot_hits (ClickHouse 00023): crawlers, AI fetchers and scripts seen by the tracker (only bots that run
// JavaScript) and in server logs (log import, CloudFront, Cloudflare). AITraffic puts four kinds of AI traffic side by
// side: visits referred by AI assistants (channel ai_assistant), visits of signed AI agents browsing for a person
// (events.ai_agent), pages AI assistants fetched for a person (bot hits of category ai_user) and AI crawler hits
// (category ai). Visits count once per visit (by its first event's day in the trend); bot figures count requests.

import (
	"context"
	"fmt"
	"time"

	"github.com/adnek-com/adnek/internal/bots"
)

// Bot report limits.
const (
	botTopRows = 100 // top bots and top pages
	aiTopRows  = 10  // sources and pages per AI traffic kind
)

// BotsQuery selects the period of the Bots report and optionally one category or bot.
type BotsQuery struct {
	From     string `query:"from" json:"from" doc:"First day, YYYY-MM-DD, inclusive (required)." jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To       string `query:"to" json:"to" doc:"Last day, YYYY-MM-DD, inclusive (required)." jsonschema:"Last day, YYYY-MM-DD, inclusive."`
	Timezone string `query:"timezone" json:"timezone,omitempty" doc:"IANA timezone for the day boundaries; default: the site's." jsonschema:"IANA timezone of the day boundaries, default the site's."`
	Category string `query:"category" json:"category,omitempty" enum:"search,ai,ai_user,preview,monitor,automation,crawler,no_ua" doc:"Only bots of this category: search, ai (AI crawlers), ai_user (AI assistants fetching for a person), preview, monitor, automation, crawler or no_ua (no user agent)." jsonschema:"Only this category: search, ai (AI crawlers), ai_user (AI assistants fetching for a person), preview, monitor, automation, crawler or no_ua."`
	Bot      string `query:"bot" json:"bot,omitempty" maxLength:"64" doc:"Only this bot (a name from top_bots, e.g. GPTBot)." jsonschema:"Only this bot, a name from top_bots such as GPTBot."`
}

// BotCount is the hits of one category or source.
type BotCount struct {
	Name string `json:"name" doc:"The category or source."`
	Hits uint64 `json:"hits"`
}

// BotFigures are the hits of one bot.
type BotFigures struct {
	Bot      string `json:"bot" doc:"Product token of the user agent (GPTBot, Googlebot, curl); empty without a user agent or for a bot only the CDN recognised."`
	Category string `json:"category"`
	Hits     uint64 `json:"hits"`
	Pages    uint64 `json:"pages" doc:"Distinct paths it requested."`
	Errors   uint64 `json:"errors" doc:"Hits answered with status 400 or higher (server logs only; tracker hits have no status unless the page reported a 404)."`
	LastSeen string `json:"last_seen" doc:"Time of its latest hit in the period, RFC 3339."`
}

// BotPage is the bot hits of one path.
type BotPage struct {
	Path   string `json:"path"`
	Hits   uint64 `json:"hits"`
	Bots   uint64 `json:"bots" doc:"Distinct bots that requested it."`
	Errors uint64 `json:"errors" doc:"Hits answered with status 400 or higher."`
}

// BotTrendPoint is the hits of one category on one day.
type BotTrendPoint struct {
	Day      string `json:"day" doc:"YYYY-MM-DD in the query's timezone."`
	Category string `json:"category"`
	Hits     uint64 `json:"hits"`
}

// BotsReport is the Bots report of one site.
type BotsReport struct {
	Hits       uint64          `json:"hits" doc:"Bot requests in the period."`
	Bots       uint64          `json:"bots" doc:"Distinct bots."`
	Pages      uint64          `json:"pages" doc:"Distinct paths requested by bots."`
	Categories []BotCount      `json:"categories" nullable:"false" doc:"Hits per category, most first."`
	Sources    []BotCount      `json:"sources" nullable:"false" doc:"Hits per source: tracker (bots that ran the tracker), log, cloudfront or cloudflare."`
	TopBots    []BotFigures    `json:"top_bots" nullable:"false" doc:"Up to 100 bots, most hits first."`
	TopPages   []BotPage       `json:"top_pages" nullable:"false" doc:"Up to 100 paths, most hits first."`
	Trend      []BotTrendPoint `json:"trend" nullable:"false" doc:"Hits per day and category (days without hits are left out)."`
}

// BotsFunc computes the Bots report (Engine.Bots); querylimit wraps it.
type BotsFunc func(ctx context.Context, orgID, siteID uint32, q BotsQuery) (*BotsReport, error)

// validBotCategory lists the categories of bot_hits.
var validBotCategory = map[string]bool{bots.Search: true, bots.AI: true, bots.AIUser: true, bots.Preview: true,
	bots.Monitor: true, bots.Automation: true, bots.Crawler: true, bots.NoUA: true}

// Bots computes the Bots report of site siteID of org orgID. The caller authorizes the site (stats:read).
func (e *Engine) Bots(ctx context.Context, orgID, siteID uint32, q BotsQuery) (*BotsReport, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	start, end, _, tz, err := parsePeriod(q.From, q.To, q.Timezone, maxRangeDays)
	if err != nil {
		return nil, err
	}
	if q.Category != "" && !validBotCategory[q.Category] {
		return nil, invalid("unknown category %q", q.Category)
	}
	where := " FROM bot_hits FINAL WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts < ?"
	args := []any{orgID, siteID, start, end}
	if q.Category != "" {
		where += " AND category = ?"
		args = append(args, q.Category)
	}
	if q.Bot != "" {
		where += " AND bot = ?"
		args = append(args, q.Bot)
	}
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	out := &BotsReport{Categories: []BotCount{}, Sources: []BotCount{}, TopBots: []BotFigures{}, TopPages: []BotPage{}, Trend: []BotTrendPoint{}}
	if err := e.conn.QueryRow(ctx, "SELECT count(), uniqExact(bot), uniqExact(path)"+where, args...).
		Scan(&out.Hits, &out.Bots, &out.Pages); err != nil {
		return nil, fmt.Errorf("bots: totals: %w", err)
	}
	if out.Hits == 0 {
		return out, nil
	}
	for _, c := range []struct {
		col  string
		dest *[]BotCount
	}{{"category", &out.Categories}, {"source", &out.Sources}} {
		err := e.each(ctx, "SELECT "+c.col+", count() AS n"+where+" GROUP BY "+c.col+" ORDER BY n DESC, "+c.col, args, func(scan func(...any) error) error {
			var b BotCount
			err := scan(&b.Name, &b.Hits)
			*c.dest = append(*c.dest, b)
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("bots: %s: %w", c.col, err)
		}
	}
	err = e.each(ctx, "SELECT bot, category, count() AS n, uniqExact(path), countIf(status >= 400), max(ts)"+where+
		fmt.Sprintf(" GROUP BY bot, category ORDER BY n DESC, bot LIMIT %d", botTopRows), args, func(scan func(...any) error) error {
		var (
			b    BotFigures
			last time.Time
		)
		err := scan(&b.Bot, &b.Category, &b.Hits, &b.Pages, &b.Errors, &last)
		b.LastSeen = last.UTC().Format(time.RFC3339)
		out.TopBots = append(out.TopBots, b)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("bots: top bots: %w", err)
	}
	err = e.each(ctx, "SELECT path, count() AS n, uniqExact(bot), countIf(status >= 400)"+where+
		fmt.Sprintf(" GROUP BY path ORDER BY n DESC, path LIMIT %d", botTopRows), args, func(scan func(...any) error) error {
		var p BotPage
		err := scan(&p.Path, &p.Hits, &p.Bots, &p.Errors)
		out.TopPages = append(out.TopPages, p)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("bots: top pages: %w", err)
	}
	err = e.each(ctx, "SELECT toDate(ts, '"+tz+"') AS d, category, count()"+where+" GROUP BY d, category ORDER BY d, category", args,
		func(scan func(...any) error) error {
			var (
				p BotTrendPoint
				d time.Time
			)
			err := scan(&d, &p.Category, &p.Hits)
			p.Day = d.Format(dateLayout)
			out.Trend = append(out.Trend, p)
			return err
		})
	if err != nil {
		return nil, fmt.Errorf("bots: trend: %w", err)
	}
	return out, nil
}

// each runs a query and calls row for every row with its Scan.
func (e *Engine) each(ctx context.Context, sql string, args []any, row func(scan func(...any) error) error) error {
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

// AI traffic kinds (AITrendPoint.Kind).
const (
	AIReferrals = "referrals"
	AIAgents    = "agents"
	AIFetches   = "fetches"
	AICrawlers  = "crawlers"
)

// AITrafficQuery selects the period of the AI traffic report.
type AITrafficQuery struct {
	From     string `query:"from" json:"from" doc:"First day, YYYY-MM-DD, inclusive (required)." jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To       string `query:"to" json:"to" doc:"Last day, YYYY-MM-DD, inclusive (required)." jsonschema:"Last day, YYYY-MM-DD, inclusive."`
	Timezone string `query:"timezone" json:"timezone,omitempty" doc:"IANA timezone for the day boundaries; default: the site's." jsonschema:"IANA timezone of the day boundaries, default the site's."`
}

// AISource is one AI assistant, agent or bot of a kind.
type AISource struct {
	Name  string `json:"name" doc:"Referrals: the referring host or utm_source (chatgpt.com); agents: the agent's host (chatgpt.com); fetches and crawlers: the bot (ChatGPT-User, GPTBot)."`
	Count uint64 `json:"count" doc:"Visits (referrals, agents) or requests (fetches, crawlers)."`
}

// AIPage is the AI traffic of one path.
type AIPage struct {
	Path  string `json:"path" doc:"Referrals and agents: the entry page of the visit; fetches and crawlers: the requested path."`
	Count uint64 `json:"count"`
}

// AITrafficGroup is one kind of AI traffic.
type AITrafficGroup struct {
	Total   uint64     `json:"total" doc:"Visits (referrals, agents) or requests (fetches, crawlers) in the period."`
	Sources []AISource `json:"sources" nullable:"false" doc:"Up to 10, most first."`
	Pages   []AIPage   `json:"pages" nullable:"false" doc:"Up to 10, most first."`
}

// AITrendPoint is one kind's figure on one day.
type AITrendPoint struct {
	Day   string `json:"day" doc:"YYYY-MM-DD in the query's timezone."`
	Kind  string `json:"kind" enum:"referrals,agents,fetches,crawlers"`
	Count uint64 `json:"count"`
}

// AITrafficReport is the AI traffic report of one site.
type AITrafficReport struct {
	Referrals AITrafficGroup `json:"referrals" doc:"Visits referred by AI assistants (channel ai_assistant: ChatGPT, Claude, Perplexity, Gemini, Copilot, …)."`
	Agents    AITrafficGroup `json:"agents" doc:"Visits of AI agents browsing for a person that sign their requests (Signature-Agent header, e.g. ChatGPT agent). Agentic browsers that do not identify themselves count as people."`
	Fetches   AITrafficGroup `json:"fetches" doc:"Pages AI assistants fetched because a person asked (ChatGPT-User, Claude-User, Perplexity-User, …): bot hits of category ai_user; mostly seen in server logs."`
	Crawlers  AITrafficGroup `json:"crawlers" doc:"AI crawler requests for training and AI search (GPTBot, ClaudeBot, PerplexityBot, CCBot, …): bot hits of category ai; mostly seen in server logs."`
	Trend     []AITrendPoint `json:"trend" nullable:"false" doc:"Per day and kind (days without traffic are left out)."`
}

// AITrafficFunc computes the AI traffic report (Engine.AITraffic); querylimit wraps it.
type AITrafficFunc func(ctx context.Context, orgID, siteID uint32, q AITrafficQuery) (*AITrafficReport, error)

// AITraffic computes the AI traffic report of site siteID of org orgID. The caller authorizes the site (stats:read).
func (e *Engine) AITraffic(ctx context.Context, orgID, siteID uint32, q AITrafficQuery) (*AITrafficReport, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	start, end, _, tz, err := parsePeriod(q.From, q.To, q.Timezone, maxRangeDays)
	if err != nil {
		return nil, err
	}
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	out := &AITrafficReport{Trend: []AITrendPoint{}}
	args := []any{orgID, siteID, start, end}
	// Visits: one row per visit with its source, entry page and first day.
	for _, v := range []struct {
		kind, name, cond string
		dest             *AITrafficGroup
	}{
		{AIReferrals, "if(referrer_host != '', referrer_host, utm_source)", "channel = 'ai_assistant'", &out.Referrals},
		{AIAgents, "ai_agent", "ai_agent != ''", &out.Agents},
	} {
		visits := "(SELECT session_id, any(" + v.name + ") AS name, any(entry_path) AS entry, toDate(min(ts), '" + tz + "') AS d" +
			" FROM events WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts < ? AND " + v.cond + " GROUP BY session_id)"
		g, err := e.aiGroup(ctx, "SELECT name, count() AS n FROM "+visits+" GROUP BY name ORDER BY n DESC, name",
			"SELECT entry, count() AS n FROM "+visits+fmt.Sprintf(" GROUP BY entry ORDER BY n DESC, entry LIMIT %d", aiTopRows), args)
		if err != nil {
			return nil, fmt.Errorf("ai traffic: %s: %w", v.kind, err)
		}
		*v.dest = g
		if err := e.aiTrend(ctx, out, v.kind, "SELECT d, count() FROM "+visits+" GROUP BY d ORDER BY d", args); err != nil {
			return nil, fmt.Errorf("ai traffic: %s trend: %w", v.kind, err)
		}
	}
	// Bot hits.
	for _, b := range []struct {
		kind, cat string
		dest      *AITrafficGroup
	}{{AIFetches, bots.AIUser, &out.Fetches}, {AICrawlers, bots.AI, &out.Crawlers}} {
		where := " FROM bot_hits FINAL WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts < ? AND category = '" + b.cat + "'"
		g, err := e.aiGroup(ctx, "SELECT bot, count() AS n"+where+" GROUP BY bot ORDER BY n DESC, bot",
			"SELECT path, count() AS n"+where+fmt.Sprintf(" GROUP BY path ORDER BY n DESC, path LIMIT %d", aiTopRows), args)
		if err != nil {
			return nil, fmt.Errorf("ai traffic: %s: %w", b.kind, err)
		}
		*b.dest = g
		if err := e.aiTrend(ctx, out, b.kind, "SELECT toDate(ts, '"+tz+"') AS d, count()"+where+" GROUP BY d ORDER BY d", args); err != nil {
			return nil, fmt.Errorf("ai traffic: %s trend: %w", b.kind, err)
		}
	}
	return out, nil
}

// aiGroup reads a kind's sources (every source, for the total; the top ones are kept) and its top pages.
func (e *Engine) aiGroup(ctx context.Context, sourcesSQL, pagesSQL string, args []any) (AITrafficGroup, error) {
	g := AITrafficGroup{Sources: []AISource{}, Pages: []AIPage{}}
	err := e.each(ctx, sourcesSQL, args, func(scan func(...any) error) error {
		var s AISource
		if err := scan(&s.Name, &s.Count); err != nil {
			return err
		}
		g.Total += s.Count
		if len(g.Sources) < aiTopRows {
			g.Sources = append(g.Sources, s)
		}
		return nil
	})
	if err != nil || g.Total == 0 {
		return g, err
	}
	err = e.each(ctx, pagesSQL, args, func(scan func(...any) error) error {
		var p AIPage
		err := scan(&p.Path, &p.Count)
		g.Pages = append(g.Pages, p)
		return err
	})
	return g, err
}

// aiTrend appends a kind's (day, count) rows to the report's trend.
func (e *Engine) aiTrend(ctx context.Context, out *AITrafficReport, kind, sql string, args []any) error {
	return e.each(ctx, sql, args, func(scan func(...any) error) error {
		var (
			d time.Time
			n uint64
		)
		err := scan(&d, &n)
		out.Trend = append(out.Trend, AITrendPoint{Day: d.Format(dateLayout), Kind: kind, Count: n})
		return err
	})
}
