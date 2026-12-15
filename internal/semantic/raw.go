package semantic

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Raw data (docs/data-export.md): the stored event rows of one website or app, paged in a stable order, and its visit
// rows, for the raw events API and the daily bucket export. Visitor-level fields (visitor_id, user_id) are filled only
// when the caller says so (Scope.VisitorLevel for the API, the org's export setting for the bucket). All SQL is fixed;
// values are bound.

// Raw events limits.
const (
	// RawMaxLimit caps the events per page.
	RawMaxLimit     = 10000
	rawDefaultLimit = 1000
	// RawMaxDays caps the range of one raw events request.
	RawMaxDays = 31
)

// RawEventsQuery selects one page of a site's events, oldest first (keyset paging on ts and event id).
type RawEventsQuery struct {
	From, To   string // YYYY-MM-DD, inclusive
	Timezone   string // IANA, "" = UTC
	Cursor     string // RawEventPage.NextCursor of the previous page
	Limit      int    // default 1000, max RawMaxLimit
	VisitorIDs bool   // fill visitor_id and user_id (visitor-level data)
}

// RawEvent is one stored event row. Text values were sent by visitors of the site or app. No IP address and no user
// agent are stored, so none are exported.
type RawEvent struct {
	ID             string            `json:"id" doc:"Event id (UUID), unique per event."`
	SiteID         uint32            `json:"site_id"`
	TS             time.Time         `json:"ts" doc:"Event time, UTC, milliseconds."`
	VisitID        string            `json:"visit_id" doc:"The visit (16 hex digits): joins events with the visits export. Random per visit, it identifies nobody."`
	VisitorID      *string           `json:"visitor_id" doc:"Visitor id (16 hex digits): with consent the id the tracker keeps (adnek_vid), else the cookieless daily id. null without visitor-level access."`
	UserID         *string           `json:"user_id" doc:"Pseudonymised user id (HMAC of the id passed to setUserId); empty without one, null without visitor-level access."`
	Consent        bool              `json:"consent" doc:"The visitor id comes from consent and is kept across days."`
	Type           string            `json:"type" doc:"pageview, event, outlink, download, search, product_view, cart_update, order, page_engagement, content_impression, content_interaction, app_install, app_update or exception."`
	Name           string            `json:"name" doc:"Event name; outlinks and downloads: the target URL; exceptions: the type."`
	URL            string            `json:"url"`
	Path           string            `json:"path"`
	Host           string            `json:"host"`
	Title          string            `json:"title"`
	Referrer       string            `json:"referrer"`
	ReferrerHost   string            `json:"referrer_host"`
	Channel        string            `json:"channel"`
	UTMSource      string            `json:"utm_source"`
	UTMMedium      string            `json:"utm_medium"`
	UTMCampaign    string            `json:"utm_campaign"`
	UTMTerm        string            `json:"utm_term"`
	UTMContent     string            `json:"utm_content"`
	Country        string            `json:"country" doc:"ISO 3166-1 alpha-2; empty if unknown."`
	Region         string            `json:"region"`
	City           string            `json:"city"`
	DeviceType     string            `json:"device_type"`
	DeviceModel    string            `json:"device_model"`
	OS             string            `json:"os"`
	OSVersion      string            `json:"os_version"`
	Browser        string            `json:"browser"`
	BrowserVersion string            `json:"browser_version"`
	Screen         string            `json:"screen"`
	Language       string            `json:"language"`
	Value          float64           `json:"value"`
	DurationMS     uint32            `json:"duration_ms" doc:"page_engagement: engaged time in milliseconds."`
	Revenue        float64           `json:"revenue" doc:"Orders: the grand total; cart updates: the cart total."`
	OrderID        string            `json:"order_id"`
	Currency       string            `json:"currency"`
	AppVersion     string            `json:"app_version"`
	AppBuild       string            `json:"app_build"`
	Platform       string            `json:"platform"`
	NetworkType    string            `json:"network_type" doc:"Apps: wifi, cellular, ethernet, other or offline when the event happened; empty for websites."`
	SDK            string            `json:"sdk" doc:"Tracker or SDK that sent the event, e.g. web/1.4.0 or flutter/0.1.1; empty when none was sent."`
	Props          map[string]string `json:"props" nullable:"false" doc:"Event properties and custom dimensions."`
}

// RawEventPage is one page of events, oldest first.
type RawEventPage struct {
	Events     []RawEvent `json:"events" nullable:"false"`
	NextCursor string     `json:"next_cursor,omitempty" doc:"Pass as cursor for the next page; absent on the last page."`
}

// RawEventsFunc is Engine.RawEvents (wrapped by querylimit for the API).
type RawEventsFunc func(ctx context.Context, orgID, siteID uint32, q RawEventsQuery) (*RawEventPage, error)

// rawEventsSQL reads events of one site in [lo, hi); %[1]s is the channel expression, %[2]s the keyset condition.
// FINAL: a queue redelivery must not export an event twice.
const rawEventsSQL = `SELECT event_id, site_id, ts, session_id, visitor_id, user_id, consent, type, name, url, path, host, title,
 referrer, referrer_host, toString(%[1]s), utm_source, utm_medium, utm_campaign, utm_term, utm_content, country, region,
 city, device_type, device_model, os, os_version, browser, browser_version, screen, language, value, duration_ms,
 toFloat64(revenue), order_id, currency, app_version, app_build, platform, network_type, sdk, props
FROM events FINAL
WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts < ?%[2]s
ORDER BY ts, event_id
LIMIT ?`

// RawEvents returns one page of the events of site siteID in the range, oldest first.
//
// Each page reads one UTC day at a time from the cursor on (the events sorting key starts with the day), so a page
// costs about one day's scan however long the range is.
// ponytail: the keyset filter on ts and event_id is not part of the sorting key, so a page sorts the rest of its day;
// a sorting key on (ts, event_id) or a projection would make deep pages of very busy days cheaper.
func (e *Engine) RawEvents(ctx context.Context, orgID, siteID uint32, q RawEventsQuery) (*RawEventPage, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	limit := q.Limit
	if limit == 0 {
		limit = rawDefaultLimit
	}
	if limit < 0 || limit > RawMaxLimit {
		return nil, invalid("limit must be 1-%d", RawMaxLimit)
	}
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, RawMaxDays)
	if err != nil {
		return nil, err
	}
	keyset, keysetArgs := "", []any(nil)
	if q.Cursor != "" {
		ms, id, ok := parseRawCursor(q.Cursor)
		if !ok {
			return nil, invalid("cursor is invalid")
		}
		if lo := time.UnixMilli(ms).UTC().Truncate(time.Second); lo.After(start) {
			start = lo
		}
		keyset = " AND (toUnixTimestamp64Milli(ts) > ? OR (toUnixTimestamp64Milli(ts) = ? AND event_id > toUUID(?)))"
		keysetArgs = []any{ms, ms, id}
	}
	sqlText := fmt.Sprintf(rawEventsSQL, e.catalogFor(orgID, Query{}).channelColumn(), keyset)
	qctx, cancel := e.queryContext(ctx)
	defer cancel()
	out := &RawEventPage{Events: []RawEvent{}}
	for lo := start; lo.Before(end) && len(out.Events) <= limit; {
		hi := lo.Truncate(24 * time.Hour).Add(24 * time.Hour)
		if hi.After(end) {
			hi = end
		}
		args := slices.Concat([]any{orgID, siteID, lo, hi}, keysetArgs, []any{limit + 1 - len(out.Events)})
		if err := e.rawEventRows(qctx, sqlText, args, q.VisitorIDs, &out.Events); err != nil {
			return nil, err
		}
		lo = hi
	}
	if len(out.Events) > limit { // the extra row only says there is a next page
		out.Events = out.Events[:limit]
		last := out.Events[limit-1]
		out.NextCursor = strconv.FormatInt(last.TS.UnixMilli(), 10) + "." + last.ID
	}
	return out, nil
}

func (e *Engine) rawEventRows(ctx context.Context, sqlText string, args []any, visitorIDs bool, out *[]RawEvent) error {
	rows, err := e.conn.Query(ctx, sqlText, args...)
	if err != nil {
		return fmt.Errorf("raw events: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			x        RawEvent
			id       uuid.UUID
			sid, vid uint64
			uid      string
			consent  uint8
		)
		if err := rows.Scan(&id, &x.SiteID, &x.TS, &sid, &vid, &uid, &consent, &x.Type, &x.Name, &x.URL, &x.Path, &x.Host,
			&x.Title, &x.Referrer, &x.ReferrerHost, &x.Channel, &x.UTMSource, &x.UTMMedium, &x.UTMCampaign, &x.UTMTerm,
			&x.UTMContent, &x.Country, &x.Region, &x.City, &x.DeviceType, &x.DeviceModel, &x.OS, &x.OSVersion, &x.Browser,
			&x.BrowserVersion, &x.Screen, &x.Language, &x.Value, &x.DurationMS, &x.Revenue, &x.OrderID, &x.Currency,
			&x.AppVersion, &x.AppBuild, &x.Platform, &x.NetworkType, &x.SDK, &x.Props); err != nil {
			return fmt.Errorf("raw events scan: %w", err)
		}
		x.ID, x.TS, x.Consent = id.String(), x.TS.UTC(), consent > 0
		x.VisitID = rawID(sid)
		if visitorIDs {
			v := rawID(vid)
			x.VisitorID, x.UserID = &v, &uid
		}
		if x.Props == nil {
			x.Props = map[string]string{}
		}
		*out = append(*out, x)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("raw events rows: %w", err)
	}
	return nil
}

// rawID formats a stored visit or visitor id as 16 hex digits (the form the GDPR tools accept).
func rawID(id uint64) string { return fmt.Sprintf("%016x", id) }

// parseRawCursor splits "<ts ms>.<event uuid>" (RawEventPage.NextCursor).
func parseRawCursor(s string) (int64, string, bool) {
	msText, id, ok := strings.Cut(s, ".")
	ms, err := strconv.ParseInt(msText, 10, 64)
	if !ok || err != nil || ms < 0 {
		return 0, "", false
	}
	u, err := uuid.Parse(id)
	if err != nil {
		return 0, "", false
	}
	return ms, u.String(), true
}

// RawVisit is one visit of the visits export: the visit row of the visits table, stitched across UTC midnight.
type RawVisit struct {
	ID             string    `json:"id" doc:"The visit (16 hex digits), as visit_id in the events export."`
	SiteID         uint32    `json:"site_id"`
	VisitorID      *string   `json:"visitor_id" doc:"16 hex digits; null unless visitor-level export is on."`
	Start          time.Time `json:"start"`
	Duration       float64   `json:"duration" doc:"Seconds between the first and the last action."`
	Actions        uint64    `json:"actions"`
	Pageviews      uint64    `json:"pageviews"`
	Events         uint64    `json:"events"`
	Outlinks       uint64    `json:"outlinks"`
	Downloads      uint64    `json:"downloads"`
	Orders         uint64    `json:"orders"`
	Carts          uint64    `json:"carts"`
	Revenue        float64   `json:"revenue"`
	Installs       uint64    `json:"installs"`
	Updates        uint64    `json:"updates"`
	Exceptions     uint64    `json:"exceptions"`
	Crashes        uint64    `json:"crashes"`
	EntryPath      string    `json:"entry_path"`
	Channel        string    `json:"channel"`
	ReferrerHost   string    `json:"referrer_host"`
	UTMSource      string    `json:"utm_source"`
	UTMMedium      string    `json:"utm_medium"`
	UTMCampaign    string    `json:"utm_campaign"`
	UTMTerm        string    `json:"utm_term"`
	UTMContent     string    `json:"utm_content"`
	Country        string    `json:"country"`
	Region         string    `json:"region"`
	City           string    `json:"city"`
	DeviceType     string    `json:"device_type"`
	OS             string    `json:"os"`
	Browser        string    `json:"browser"`
	BrowserVersion string    `json:"browser_version"`
	Screen         string    `json:"screen"`
	Language       string    `json:"language"`
	AppVersion     string    `json:"app_version"`
	AppBuild       string    `json:"app_build"`
	Platform       string    `json:"platform"`
}

// EachRawVisit calls fn for every visit of site siteID that started on the UTC day day (YYYY-MM-DD), ordered by start,
// and returns how many it passed. visitorIDs fills visitor_id.
func (e *Engine) EachRawVisit(ctx context.Context, orgID, siteID uint32, day string, visitorIDs bool, fn func(RawVisit) error) (int, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	start, end, _, _, err := parsePeriod(day, day, "", 1)
	if err != nil {
		return 0, err
	}
	cat := e.catalogFor(orgID, Query{})
	cols := []string{"entry_path", cat.channelColumn(), "referrer_host", "utm_source", "utm_medium", "utm_campaign", "utm_term",
		"utm_content", "country", "region", "city", "device_type", "os", "browser", "browser_version", "screen", "language",
		"app_version", "app_build", "platform"}
	src, args := cat.sessionsSource(orgID, []uint32{siteID}, start, end, cols, nil, nil)
	var d strings.Builder
	for i := range cols {
		fmt.Fprintf(&d, ", toString(d%d)", i)
	}
	sqlText := "SELECT session_id, s_visitor, s_start, toFloat64(s_dur), s_actions, s_pv, s_ev, s_ol, s_dl, s_ord, s_cart, toFloat64(s_rev)," +
		" s_inst, s_upd, s_exc, s_crash" + d.String() + " FROM " + src + " ORDER BY s_start, session_id"
	qctx, cancel := e.queryContext(ctx)
	defer cancel()
	rows, err := e.conn.Query(qctx, sqlText, args...)
	if err != nil {
		return 0, fmt.Errorf("raw visits: %w", err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var (
			x        RawVisit
			sid, vid uint64
		)
		if err := rows.Scan(&sid, &vid, &x.Start, &x.Duration, &x.Actions, &x.Pageviews, &x.Events, &x.Outlinks, &x.Downloads,
			&x.Orders, &x.Carts, &x.Revenue, &x.Installs, &x.Updates, &x.Exceptions, &x.Crashes, &x.EntryPath, &x.Channel,
			&x.ReferrerHost, &x.UTMSource, &x.UTMMedium, &x.UTMCampaign, &x.UTMTerm, &x.UTMContent, &x.Country, &x.Region,
			&x.City, &x.DeviceType, &x.OS, &x.Browser, &x.BrowserVersion, &x.Screen, &x.Language, &x.AppVersion, &x.AppBuild,
			&x.Platform); err != nil {
			return n, fmt.Errorf("raw visits scan: %w", err)
		}
		x.ID, x.SiteID, x.Start = rawID(sid), siteID, x.Start.UTC()
		if visitorIDs {
			v := rawID(vid)
			x.VisitorID = &v
		}
		if err := fn(x); err != nil {
			return n, err
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return n, fmt.Errorf("raw visits rows: %w", err)
	}
	return n, nil
}
