package semantic

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

// Visits log limits.
const (
	visitsMaxDays      = 366
	visitsDefaultLimit = 25
	// VisitsMaxLimit caps the visits per page.
	VisitsMaxLimit   = 100
	visitMaxActions  = 1000
	profileMaxVisits = 200
	// ProfileDays is how far back the profile of a consented (persistent) visitor id or of a user id is searched.
	ProfileDays     = 366
	profileLookback = ProfileDays * 24 * time.Hour
)

// ErrVisitNotFound is returned for unknown, foreign or expired visit and visitor keys.
var ErrVisitNotFound = errors.New("visit not found")

// VisitsQuery selects one page of a site's visits, newest first.
type VisitsQuery struct {
	From, To string // YYYY-MM-DD, inclusive
	Timezone string // IANA, "" = UTC
	Filters  []Filter
	Cursor   string // VisitList.NextCursor of the previous page
	Limit    int    // default 25, max 100
}

// VisitGoal is a goal converted in a visit or by an action.
type VisitGoal struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Visit is one visit of the visits log. Privacy: no IP, no user agent, no stored ids; visit and visitor are
// opaque site-bound keys. Text values were sent by visitors of the site or app.
type Visit struct {
	ID                string      `json:"id" doc:"Opaque visit key for GET /api/v1/sites/{id}/visits/{visit_id}."`
	VisitorID         string      `json:"visitor_id" doc:"Opaque visitor key (pseudonym) for GET /api/v1/sites/{id}/visitors/{visitor_id}."`
	PersistentVisitor bool        `json:"persistent_visitor" doc:"true: the visitor id comes from consent and is kept across days; false: cookieless id, which rotates daily at midnight in the site's time zone."`
	Start             time.Time   `json:"start"`
	End               time.Time   `json:"end" doc:"Time of the last action."`
	Duration          int64       `json:"duration" doc:"Seconds between the first and the last action."`
	Actions           uint64      `json:"actions"`
	Pageviews         uint64      `json:"pageviews"`
	Events            uint64      `json:"events"`
	Outlinks          uint64      `json:"outlinks"`
	Downloads         uint64      `json:"downloads"`
	EntryPage         string      `json:"entry_page"`
	ExitPage          string      `json:"exit_page" doc:"Path of the last pageview; empty without pageviews."`
	Channel           string      `json:"channel" doc:"direct, search, social, ai_assistant, campaign, email, other_websites or own_websites (referred by another website or app of the organization); empty means direct."`
	ReferrerHost      string      `json:"referrer_host"`
	UTMSource         string      `json:"utm_source"`
	UTMMedium         string      `json:"utm_medium"`
	UTMCampaign       string      `json:"utm_campaign"`
	Country           string      `json:"country" doc:"ISO 3166-1 alpha-2; empty if unknown."`
	Region            string      `json:"region"`
	City              string      `json:"city"`
	DeviceType        string      `json:"device_type"`
	OS                string      `json:"os" doc:"Operating system family (never the user agent)."`
	Browser           string      `json:"browser" doc:"Browser family (never the user agent)."`
	Goals             []VisitGoal `json:"goals" nullable:"false" doc:"Active goals of the site converted in the visit."`
	GoalRevenue       *float64    `json:"goal_revenue" doc:"Sum of the values of the converted goals (site currency); null when none has a value."`
	Orders            uint64      `json:"orders" doc:"Ecommerce orders placed in the visit."`
	OrderRevenue      float64     `json:"order_revenue" doc:"Sum of the orders' grand totals (site currency)."`
}

// VisitList is one page of visits, newest first.
type VisitList struct {
	Visits     []Visit `json:"visits" nullable:"false"`
	NextCursor string  `json:"next_cursor,omitempty" doc:"Pass as cursor for the next (older) page; absent on the last page."`
}

// VisitAction is one action of a visit.
type VisitAction struct {
	TS       time.Time   `json:"ts"`
	Offset   int64       `json:"offset" doc:"Seconds since the first action of the visit."`
	Duration *int64      `json:"duration" doc:"Seconds until the next action; null for the last action."`
	Type     string      `json:"type" doc:"pageview, event, outlink or download."`
	Path     string      `json:"path" doc:"Page path the action happened on (no query string)."`
	Title    string      `json:"title"`
	Name     string      `json:"name" doc:"Events: the event name; outlinks and downloads: the target URL."`
	Value    float64     `json:"value" doc:"Event value; 0 when none was sent."`
	Revenue  float64     `json:"revenue" doc:"Orders: the grand total; cart updates: the cart total (site currency); 0 otherwise."`
	Search   string      `json:"search,omitempty" doc:"Site-search keyword of a search results pageview."`
	Goals    []VisitGoal `json:"goals" nullable:"false" doc:"Goals this action converted."`
}

// VisitDetail is a visit with its actions in order.
type VisitDetail struct {
	Visit
	ActionList []VisitAction `json:"action_list" nullable:"false"`
	Truncated  bool          `json:"truncated" doc:"The visit has more than 1000 actions; the first 1000 are listed."`
	// RecordingIDs are the session recordings of the visit (recordings.go), oldest first.
	RecordingIDs []string `json:"recording_ids" nullable:"false" doc:"Session recordings of the visit (GET /api/v1/sites/{id}/recordings/{recording_id}), oldest first; empty when none."`
}

// ProfileDevice and ProfileLocation count a visitor's visits per device and place.
type ProfileDevice struct {
	DeviceType string `json:"device_type"`
	Browser    string `json:"browser"`
	OS         string `json:"os"`
	Visits     int    `json:"visits"`
}

// ProfileLocation is one place of a visitor's visits.
type ProfileLocation struct {
	Country string `json:"country"`
	Region  string `json:"region"`
	City    string `json:"city"`
	Visits  int    `json:"visits"`
}

// ProfileGoal counts the visits of a visitor that converted a goal.
type ProfileGoal struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Conversions int    `json:"conversions"`
}

// VisitorProfile is every visit of one visitor id within its lifetime, with aggregates over them.
type VisitorProfile struct {
	VisitorID  string `json:"visitor_id"`
	Persistent bool   `json:"persistent" doc:"true: consented id, searched over the last 366 days; false: cookieless id, which rotates daily at midnight in the site's time zone, so the profile covers one day."`
	ProfileSummary
}

// UserProfile is every visit with one user id in the last 366 days, from every device and browser, with aggregates.
type UserProfile struct {
	UserID   string `json:"user_id" doc:"Pseudonymised user id (HMAC, 64 hex characters); the raw id is never stored."`
	Visitors int    `json:"visitors" doc:"Distinct visitor ids (browsers or devices; cookieless ones per day) the listed visits came from."`
	ProfileSummary
}

// ProfileSummary is the visits of a visitor or user profile and the aggregates over them.
type ProfileSummary struct {
	From         time.Time         `json:"searched_from" doc:"Start of the searched window."`
	To           time.Time         `json:"searched_to" doc:"End of the searched window."`
	VisitCount   int               `json:"visit_count" doc:"Visits listed (at most 200)."`
	Actions      uint64            `json:"actions"`
	Duration     int64             `json:"duration" doc:"Sum of the visit durations, seconds."`
	FirstSeen    time.Time         `json:"first_seen"`
	LastSeen     time.Time         `json:"last_seen"`
	Devices      []ProfileDevice   `json:"devices" nullable:"false"`
	Locations    []ProfileLocation `json:"locations" nullable:"false"`
	Goals        []ProfileGoal     `json:"goals" nullable:"false"`
	GoalRevenue  *float64          `json:"goal_revenue" doc:"Sum of the visits' goal revenue; null when none."`
	Orders       uint64            `json:"orders"`
	OrderRevenue float64           `json:"order_revenue" doc:"Sum of the orders' grand totals (site currency)."`
	Visits       []Visit           `json:"visits" nullable:"false" doc:"Newest first."`
	Truncated    bool              `json:"truncated" doc:"More visits exist; the latest 200 are listed and aggregated."`
}

// VisitLog serves the visits log and visitor profiles (visitor-level data: callers check visits:read and the
// site's visitor log switch, and audit every access). All SQL is fixed; values are bound.
type VisitLog struct {
	e      *Engine
	keys   *idKeys
	now    func() time.Time
	secret []byte // ADNEK_SECRET_KEY: user id hashes (gdpr.go)
	// maxGroupID returns the highest former site group id ever issued (UseGroupIDs); nil: none are tried.
	maxGroupID func(context.Context) (uint32, error)
}

// NewVisitLog returns the visits log over e. secret (ADNEK_SECRET_KEY) derives the key of the opaque visit and
// visitor keys; nil uses a random key, so keys handed out stop resolving after a restart.
func NewVisitLog(e *Engine, secret []byte) (*VisitLog, error) {
	k, err := newIDKeys(secret)
	if err != nil {
		return nil, err
	}
	return &VisitLog{e: e, keys: k, now: time.Now, secret: secret}, nil
}

// visitSummarySQL aggregates the events of each matching visit into one Visit row; actions leave out the passive
// types, like the visits table (event.PassiveTypesSQL), and the duration runs to the last event of any type, as there.
// %[1]s is the per-action goal array expression, %[2]s the extra WHERE condition, %[3]d the limit, %[4]s the channel expression (network-aware). FINAL: a queue redelivery must not show an
// action twice (few rows: the condition selects single visits or one visitor).
const visitSummarySQL = `SELECT session_id, any(visitor_id), max(consent), min(ts) AS s_start, max(ts),
 countIf(type NOT IN ` + event.PassiveTypesSQL + `), countIf(type = 'pageview'), countIf(type = 'event'), countIf(type = 'outlink'), countIf(type = 'download'),
 any(entry_path), argMaxIf(path, ts, type = 'pageview'), any(toString(%[4]s)), any(referrer_host), any(utm_source),
 any(utm_medium), any(utm_campaign), any(country), any(region), any(city), any(device_type), any(os), any(browser),
 groupUniqArrayArray(%[1]s), countIf(type = 'order'), sumIf(toFloat64(revenue), type = 'order')
FROM events FINAL
WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts < ? AND %[2]s
GROUP BY session_id
ORDER BY s_start DESC, session_id DESC
LIMIT %[3]d`

// visitHiddenTypes are the event types the visit timeline leaves out: passive types that only
// describe a page (engagement, content impressions, forms, media). Product views, app installs and updates, refunds and
// exceptions are passive too but shown.
const visitHiddenTypes = `('page_engagement', 'content_impression', 'form', 'media')`

// visitActionsSQL lists the actions of one visit in order, with its exceptions; %[1]s is the goal array expression.
const visitActionsSQL = `SELECT ts, type, path, title, name, value, toFloat64(revenue), props['search'], %[1]s
FROM events FINAL
WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts < ? AND session_id = ?
 AND type NOT IN ` + visitHiddenTypes + `
ORDER BY ts, event_id
LIMIT ?`

// siteGoals returns the active goals of siteID, the per-action expression of the goal ids an action converts
// (trusted SQL; ids are numbers) and its args. Visit goals read the visit's events in [lo, hi), the window the caller reads.
func (v *VisitLog) siteGoals(ctx context.Context, orgID, siteID uint32, lo, hi time.Time) (map[int64]sites.Goal, string, []any, error) {
	byID := map[int64]sites.Goal{}
	if v.e.goals == nil {
		return byID, "CAST([], 'Array(Int64)')", nil, nil
	}
	all, err := v.e.goals.get(ctx, orgID, false)
	if err != nil {
		return nil, "", nil, fmt.Errorf("load goals: %w", err)
	}
	scope, scopeArgs := eventScope(orgID, []uint32{siteID}, lo, hi)
	var parts []string
	var args []any
	for _, g := range all {
		if g.SiteID != siteID || g.Archived {
			continue
		}
		cond, a := goalCondition(g, scope, scopeArgs)
		parts = append(parts, "if("+cond+", toInt64("+strconv.FormatInt(g.ID, 10)+"), toInt64(0))")
		args = append(args, a...)
		byID[g.ID] = g
	}
	if len(parts) == 0 {
		return byID, "CAST([], 'Array(Int64)')", nil, nil
	}
	return byID, "arrayFilter(x -> x != 0, [" + strings.Join(parts, ", ") + "])", args, nil
}

// summaries runs visitSummarySQL for the visits matching cond in [lo, hi).
func (v *VisitLog) summaries(ctx context.Context, orgID, siteID uint32, lo, hi time.Time, cond string, condArgs []any, limit int) ([]Visit, error) {
	goals, expr, goalArgs, err := v.siteGoals(ctx, orgID, siteID, lo, hi)
	if err != nil {
		return nil, err
	}
	ctx, cancel := v.e.queryContext(ctx)
	defer cancel()
	args := slices.Concat(goalArgs, []any{orgID, siteID, lo, hi}, condArgs)
	rows, err := v.e.conn.Query(ctx, fmt.Sprintf(visitSummarySQL, expr, cond, limit, v.e.catalogFor(orgID, Query{}).channelColumn()), args...)
	if err != nil {
		return nil, fmt.Errorf("visits query: %w", err)
	}
	defer rows.Close()
	out := []Visit{}
	for rows.Next() {
		var (
			x          Visit
			sid, vid   uint64
			consent    uint8
			goalIDs    []int64
			start, end time.Time
		)
		if err := rows.Scan(&sid, &vid, &consent, &start, &end, &x.Actions, &x.Pageviews, &x.Events, &x.Outlinks,
			&x.Downloads, &x.EntryPage, &x.ExitPage, &x.Channel, &x.ReferrerHost, &x.UTMSource, &x.UTMMedium,
			&x.UTMCampaign, &x.Country, &x.Region, &x.City, &x.DeviceType, &x.OS, &x.Browser, &goalIDs, &x.Orders, &x.OrderRevenue); err != nil {
			return nil, fmt.Errorf("visits scan: %w", err)
		}
		x.Start, x.End = start.UTC(), end.UTC()
		x.Duration = int64(x.End.Sub(x.Start) / time.Second)
		x.PersistentVisitor = consent > 0
		day := x.Start.Truncate(24 * time.Hour)
		x.ID = v.keys.encode(keyVisit, siteID, keyRef{ID: sid, Day: day})
		vday := day
		if x.PersistentVisitor { // one stable key per consented visitor
			vday = time.Unix(0, 0).UTC()
		}
		x.VisitorID = v.keys.encode(keyVisitor, siteID, keyRef{ID: vid, Day: vday, Persistent: x.PersistentVisitor})
		x.Goals, x.GoalRevenue = visitGoals(goalIDs, goals)
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("visits rows: %w", err)
	}
	return out, nil
}

// visitGoals names goal ids (sorted by id) and sums their values; revenue is nil when no converted goal has one.
func visitGoals(ids []int64, goals map[int64]sites.Goal) ([]VisitGoal, *float64) {
	slices.Sort(ids)
	out := []VisitGoal{}
	var rev *float64
	for _, id := range ids {
		g, ok := goals[id]
		if !ok {
			continue
		}
		out = append(out, VisitGoal{ID: id, Name: g.Name})
		if g.Value != nil {
			sum := *g.Value
			if rev != nil {
				sum += *rev
			}
			rev = &sum
		}
	}
	return out, rev
}

// visitConds turns filters into conditions on visit rows (visits table), like transitions: visit-level filters
// compare the visit's column; event-level filters keep visits with a matching action (page/url/title: a matching
// pageview; negative ops: visits without one) and never remove single actions.
func (c *Catalog) visitConds(orgID, siteID uint32, start, end time.Time, filters []Filter) ([]string, []any, error) {
	if len(filters) > maxFilters {
		return nil, nil, invalid("at most %d filters", maxFilters)
	}
	scope, scopeArgs := eventScope(orgID, []uint32{siteID}, start.Add(-24*time.Hour), end.Add(24*time.Hour))
	var conds []string
	var args []any
	for _, f := range filters {
		d, cond, fargs, err := c.filterSQL(f, scope, scopeArgs)
		if err != nil {
			return nil, nil, err
		}
		if d.session {
			conds, args = append(conds, cond), append(args, fargs...)
			continue
		}
		in := "IN"
		if pos, neg := negated[f.Op]; neg {
			in, cond = "NOT IN", condition(d.column, pos, len(f.Values))
		} else if d.page {
			cond = "type = 'pageview' AND " + cond
		}
		conds = append(conds, "session_id "+in+" (SELECT session_id FROM events WHERE "+scope+" AND "+cond+")")
		args = slices.Concat(args, scopeArgs, fargs)
	}
	return conds, args, nil
}

// Visits returns one page of the visits of site siteID that started in the range and match the filters,
// newest first (keyset paging on start and visit).
//
// ponytail: two queries per page (visit ids from the visits table, then their summaries from events). A visit
// list of the busiest sites over a long range sorts all matching visits for the first page; narrow the range or add
// filters if that hits the query timeout.
func (v *VisitLog) Visits(ctx context.Context, orgID, siteID uint32, q VisitsQuery) (*VisitList, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	limit := q.Limit
	if limit == 0 {
		limit = visitsDefaultLimit
	}
	if limit < 0 || limit > VisitsMaxLimit {
		return nil, invalid("limit must be 1-%d", VisitsMaxLimit)
	}
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, visitsMaxDays)
	if err != nil {
		return nil, err
	}
	cat := v.e.catalogFor(orgID, Query{}) // network-aware channel
	conds, condArgs, err := cat.visitConds(orgID, siteID, start, end, q.Filters)
	if err != nil {
		return nil, err
	}
	keyset, keysetArgs := "", []any(nil)
	if q.Cursor != "" {
		ms, ref, ok := v.parseCursor(siteID, q.Cursor)
		if !ok {
			return nil, invalid("cursor is invalid")
		}
		if t := time.UnixMilli(ms + 1).UTC(); t.Before(end) {
			end = t // the next page starts at or before the cursor
		}
		keyset = " WHERE (toUnixTimestamp64Milli(s_start) < ? OR (toUnixTimestamp64Milli(s_start) = ? AND session_id < ?))"
		keysetArgs = []any{ms, ms, ref.ID}
	}
	out := &VisitList{Visits: []Visit{}}
	if !start.Before(end) {
		return out, nil
	}
	src, srcArgs := cat.sessionsSource(orgID, []uint32{siteID}, start, end, nil, conds, condArgs)
	pageSQL := "SELECT session_id, s_start FROM " + src + keyset + " ORDER BY s_start DESC, session_id DESC LIMIT ?"
	qctx, cancel := v.e.queryContext(ctx)
	defer cancel()
	rows, err := v.e.conn.Query(qctx, pageSQL, slices.Concat(srcArgs, keysetArgs, []any{limit + 1})...)
	if err != nil {
		return nil, fmt.Errorf("visits page: %w", err)
	}
	var ids []any
	var lo, hi time.Time
	more := false
	for rows.Next() {
		var sid uint64
		var s time.Time
		if err := rows.Scan(&sid, &s); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("visits page scan: %w", err)
		}
		if len(ids) == limit {
			more = true // the extra row only says there is a next page
			continue
		}
		ids = append(ids, sid)
		if lo.IsZero() || s.Before(lo) {
			lo = s
		}
		if s.After(hi) {
			hi = s
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("visits page rows: %w", err)
	}
	_ = rows.Close()
	if len(ids) == 0 {
		return out, nil
	}
	// Read the whole visits: actions after the range end belong to visits that started in it.
	list, err := v.summaries(ctx, orgID, siteID, lo, hi.Add(24*time.Hour),
		"session_id IN ("+placeholders(len(ids))+")", ids, len(ids))
	if err != nil {
		return nil, err
	}
	out.Visits = list
	if more && len(list) > 0 {
		last := list[len(list)-1]
		out.NextCursor = strconv.FormatInt(last.Start.UnixMilli(), 10) + "." + last.ID
	}
	return out, nil
}

// parseCursor splits "<start ms>.<visit key>" (VisitList.NextCursor).
func (v *VisitLog) parseCursor(siteID uint32, s string) (int64, keyRef, bool) {
	msText, key, ok := strings.Cut(s, ".")
	ms, err := strconv.ParseInt(msText, 10, 64)
	if !ok || err != nil || ms < 0 {
		return 0, keyRef{}, false
	}
	ref, ok := v.keys.decode(keyVisit, siteID, key)
	return ms, ref, ok
}

// Visit returns one visit with its actions and the stored visitor id (for the caller's audit pseudonym).
func (v *VisitLog) Visit(ctx context.Context, orgID, siteID uint32, key string) (*VisitDetail, uint64, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	ref, ok := v.keys.decode(keyVisit, siteID, key)
	if !ok {
		return nil, 0, ErrVisitNotFound
	}
	lo, hi := ref.Day.Add(-24*time.Hour), ref.Day.Add(48*time.Hour)
	if lo = notBefore(ctx, lo); !lo.Before(hi) { // WithSince: a visit before it is not found
		return nil, 0, ErrVisitNotFound
	}
	list, err := v.summaries(ctx, orgID, siteID, lo, hi, "session_id = ?", []any{ref.ID}, 1)
	if err != nil {
		return nil, 0, err
	}
	if len(list) == 0 {
		return nil, 0, ErrVisitNotFound
	}
	visitor, _ := v.keys.decode(keyVisitor, siteID, list[0].VisitorID)
	goals, expr, goalArgs, err := v.siteGoals(ctx, orgID, siteID, lo, hi)
	if err != nil {
		return nil, 0, err
	}
	qctx, cancel := v.e.queryContext(ctx)
	defer cancel()
	rows, err := v.e.conn.Query(qctx, fmt.Sprintf(visitActionsSQL, expr),
		slices.Concat(goalArgs, []any{orgID, siteID, lo, hi, ref.ID, visitMaxActions + 1})...)
	if err != nil {
		return nil, 0, fmt.Errorf("visit actions: %w", err)
	}
	defer rows.Close()
	d := &VisitDetail{Visit: list[0], ActionList: []VisitAction{}}
	for rows.Next() {
		var a VisitAction
		var ids []int64
		if err := rows.Scan(&a.TS, &a.Type, &a.Path, &a.Title, &a.Name, &a.Value, &a.Revenue, &a.Search, &ids); err != nil {
			return nil, 0, fmt.Errorf("visit actions scan: %w", err)
		}
		if len(d.ActionList) == visitMaxActions {
			d.Truncated = true
			break
		}
		a.TS = a.TS.UTC()
		a.Goals, _ = visitGoals(ids, goals)
		d.ActionList = append(d.ActionList, a)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("visit actions rows: %w", err)
	}
	timeline(d.ActionList)
	if d.RecordingIDs, err = v.visitRecordings(ctx, orgID, siteID, ref.ID, lo, hi); err != nil {
		return nil, 0, err
	}
	return d, visitor.ID, nil
}

// timeline sets each action's offset from the first action and the time until the next one. An exception annotates
// the page it happened on (a passive row, no action): it has no duration and does not cut the action before it short.
func timeline(as []VisitAction) {
	var next *time.Time // the time of the next action that is not an exception
	for i := len(as) - 1; i >= 0; i-- {
		as[i].Offset = int64(as[i].TS.Sub(as[0].TS) / time.Second)
		if as[i].Type == event.TypeException {
			continue
		}
		if next != nil {
			d := int64(next.Sub(as[i].TS) / time.Second)
			as[i].Duration = &d
		}
		next = &as[i].TS
	}
}

// Visitor returns the profile of one visitor key and the stored visitor id (for the caller's audit pseudonym).
func (v *VisitLog) Visitor(ctx context.Context, orgID, siteID uint32, key string) (*VisitorProfile, uint64, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	ref, ok := v.keys.decode(keyVisitor, siteID, key)
	if !ok {
		return nil, 0, ErrVisitNotFound
	}
	// A cookieless id only exists on one local day of the site (the salt rotates at its midnight), which overlaps the
	// visit's UTC day and at most one neighbour: read a day around it.
	lo, hi := ref.Day.Add(-24*time.Hour), ref.Day.Add(48*time.Hour)
	if ref.Persistent {
		now := v.now().UTC()
		lo, hi = now.Add(-profileLookback), now.Add(time.Hour)
	}
	lo = notBefore(ctx, lo)
	list, err := v.summaries(ctx, orgID, siteID, lo, hi, "visitor_id = ? AND "+linked, []any{ref.ID}, profileMaxVisits+1)
	if err != nil {
		return nil, 0, err
	}
	if len(list) == 0 {
		return nil, 0, ErrVisitNotFound
	}
	p := &VisitorProfile{VisitorID: key, Persistent: ref.Persistent, ProfileSummary: ProfileSummary{From: lo, To: hi}}
	if len(list) > profileMaxVisits {
		list, p.Truncated = list[:profileMaxVisits], true
	}
	profileAggregates(&p.ProfileSummary, list)
	return p, ref.ID, nil
}

// userIDRe matches a stored (pseudonymised) user id.
var userIDRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// User returns the profile of one stored user id (the 64-hex hash the user_id dimension shows): every visit of the
// last 366 days with at least one action carrying it, whole (actions before the sign-in included), from any device.
func (v *VisitLog) User(ctx context.Context, orgID, siteID uint32, userID string) (*UserProfile, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	if !userIDRe.MatchString(userID) {
		return nil, ErrVisitNotFound
	}
	now := v.now().UTC()
	lo, hi := notBefore(ctx, now.Add(-profileLookback)), now.Add(time.Hour)
	list, err := v.summaries(ctx, orgID, siteID, lo, hi,
		"session_id IN (SELECT session_id FROM events WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts < ? AND user_id = ? AND "+linked+")",
		[]any{orgID, siteID, lo, hi, userID}, profileMaxVisits+1)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrVisitNotFound
	}
	p := &UserProfile{UserID: userID, ProfileSummary: ProfileSummary{From: lo, To: hi}}
	if len(list) > profileMaxVisits {
		list, p.Truncated = list[:profileMaxVisits], true
	}
	profileAggregates(&p.ProfileSummary, list)
	seen := map[string]bool{}
	for _, x := range list {
		seen[x.VisitorID] = true
	}
	p.Visitors = len(seen)
	return p, nil
}

// profileAggregates fills the profile's totals and lists from its visits (newest first).
func profileAggregates(p *ProfileSummary, list []Visit) {
	p.Visits, p.VisitCount = list, len(list)
	p.LastSeen, p.FirstSeen = list[0].End, list[len(list)-1].Start
	type devKey struct{ t, b, o string }
	type locKey struct{ c, r, ci string }
	devs, locs, goals := map[devKey]int{}, map[locKey]int{}, map[int64]*ProfileGoal{}
	p.Devices, p.Locations, p.Goals = []ProfileDevice{}, []ProfileLocation{}, []ProfileGoal{}
	for _, x := range list {
		p.Actions += x.Actions
		p.Duration += x.Duration
		if x.End.After(p.LastSeen) {
			p.LastSeen = x.End
		}
		devs[devKey{x.DeviceType, x.Browser, x.OS}]++
		locs[locKey{x.Country, x.Region, x.City}]++
		for _, g := range x.Goals {
			if goals[g.ID] == nil {
				goals[g.ID] = &ProfileGoal{ID: g.ID, Name: g.Name}
			}
			goals[g.ID].Conversions++
		}
		p.Orders += x.Orders
		p.OrderRevenue += x.OrderRevenue
		if x.GoalRevenue != nil {
			sum := *x.GoalRevenue
			if p.GoalRevenue != nil {
				sum += *p.GoalRevenue
			}
			p.GoalRevenue = &sum
		}
	}
	for k, n := range devs {
		p.Devices = append(p.Devices, ProfileDevice{DeviceType: k.t, Browser: k.b, OS: k.o, Visits: n})
	}
	for k, n := range locs {
		p.Locations = append(p.Locations, ProfileLocation{Country: k.c, Region: k.r, City: k.ci, Visits: n})
	}
	for _, g := range goals {
		p.Goals = append(p.Goals, *g)
	}
	slices.SortFunc(p.Devices, func(a, b ProfileDevice) int {
		return cmpCount(a.Visits, b.Visits, a.DeviceType+a.Browser+a.OS, b.DeviceType+b.Browser+b.OS)
	})
	slices.SortFunc(p.Locations, func(a, b ProfileLocation) int {
		return cmpCount(a.Visits, b.Visits, a.Country+a.Region+a.City, b.Country+b.Region+b.City)
	})
	slices.SortFunc(p.Goals, func(a, b ProfileGoal) int { return cmpCount(a.Conversions, b.Conversions, a.Name, b.Name) })
}

// cmpCount orders by count descending, then by key.
func cmpCount(a, b int, ka, kb string) int {
	if a != b {
		return b - a
	}
	return strings.Compare(ka, kb)
}
