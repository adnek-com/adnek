package semantic

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/privacy"
)

// Data-subject requests (GDPR tools, docs/privacy-and-compliance.md §GDPR tools). A subject is the set of visits that match one
// identifier; export and deletion always cover whole visits.
const (
	// SubjectMaxVisits caps the visits one request may match: more means the identifier is not one person's
	// (e.g. country = DE), and export and deletion refuse it.
	SubjectMaxVisits = 5000
	subjectListed    = 100
)

// Subject identifier kinds (SubjectQuery.By).
const (
	SubjectVisitor   = "visitor_id"
	SubjectUserID    = "user_id"
	SubjectDimension = "dimension"
)

// SubjectQuery identifies a data subject.
type SubjectQuery struct {
	By        string `json:"by" enum:"visitor_id,user_id,dimension" doc:"visitor_id: the 16-hex id the tracker keeps in localStorage (adnek_vid) or a visitor key from the visits log; user_id: the id the website passed to adnek('setUserId'), hashed like at ingest; dimension: visits with an action whose dimension equals value."`
	Value     string `json:"value" minLength:"1" maxLength:"1000" doc:"The identifier or dimension value (exact, case-sensitive)."`
	Dimension string `json:"dimension,omitempty" maxLength:"100" doc:"by = dimension: a catalog dimension id or props.<key>, e.g. props.customer_id."`
}

// Subject is what a data-subject search found.
type Subject struct {
	VisitCount      int     `json:"visit_count" doc:"Matching visits (at most 5000 are counted)."`
	EventCount      uint64  `json:"event_count" doc:"Actions of the matching visits."`
	VisitlessErrors int     `json:"visitless_errors" doc:"Matching events that joined no visit: errors (for example backend errors without a matching visit), and forms, media, content impressions or product views sent after the visit ended; export and delete include them."`
	Truncated       bool    `json:"truncated" doc:"More than 5000 visits match: the identifier is not one person's. Export and delete refuse it."`
	Visits          []Visit `json:"visits" nullable:"false" doc:"The latest 100 matching visits, newest first."`
	// SessionIDs are the stored ids of the matching visits (export and deletion), never sent to clients.
	SessionIDs []uint64 `json:"-"`
	// Visitless are the event ids of matching exceptions that joined no visit (export and deletion), never sent.
	Visitless []uuid.UUID `json:"-"`
	// VisitorIDs are the stored visitor ids of the matching visits and visitless errors (audit pseudonyms only).
	VisitorIDs []uint64 `json:"-"`
	// from and to bound the times of the matching rows (inclusive): SubjectEvents reads only that window, not the whole
	// history.
	from, to time.Time
}

// SubjectEvent is one exported action. Text values were sent by the website or its visitors.
type SubjectEvent struct {
	VisitID        string            `json:"visit_id"`
	TS             time.Time         `json:"ts"`
	Type           string            `json:"type"`
	URL            string            `json:"url"`
	Title          string            `json:"title"`
	Referrer       string            `json:"referrer"`
	Name           string            `json:"name"`
	Value          float64           `json:"value"`
	Props          map[string]string `json:"props"`
	UserID         string            `json:"user_id" doc:"Pseudonymised user id (HMAC); the raw id is never stored."`
	Consent        bool              `json:"consent"`
	Channel        string            `json:"channel"`
	UTMSource      string            `json:"utm_source"`
	UTMMedium      string            `json:"utm_medium"`
	UTMCampaign    string            `json:"utm_campaign"`
	UTMTerm        string            `json:"utm_term"`
	UTMContent     string            `json:"utm_content"`
	Country        string            `json:"country"`
	Region         string            `json:"region"`
	City           string            `json:"city"`
	DeviceType     string            `json:"device_type"`
	OS             string            `json:"os"`
	Browser        string            `json:"browser"`
	BrowserVersion string            `json:"browser_version"`
	OSVersion      string            `json:"os_version"`
	DeviceModel    string            `json:"device_model"`
	Screen         string            `json:"screen"`
	Language       string            `json:"language"`
	Revenue        float64           `json:"revenue"`
	OrderID        string            `json:"order_id"`
	Currency       string            `json:"currency"`
}

// SubjectItem is one exported ecommerce line (product view, cart or order line).
type SubjectItem struct {
	VisitID  string    `json:"visit_id"`
	TS       time.Time `json:"ts"`
	Kind     string    `json:"kind"`
	OrderID  string    `json:"order_id"`
	SKU      string    `json:"sku"`
	Name     string    `json:"name"`
	Category string    `json:"category"`
	Price    float64   `json:"price"`
	Quantity uint32    `json:"quantity"`
	Currency string    `json:"currency"`
}

var trackerVID = regexp.MustCompile(`^[0-9a-f]{16}$`)

// subjectCond turns q into a condition on events rows and the time window to search ([lo, hi)).
func (v *VisitLog) subjectCond(ctx context.Context, orgID, siteID uint32, q SubjectQuery) (string, []any, time.Time, time.Time, error) {
	lo, hi := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), v.now().UTC().Add(24*time.Hour)
	val := strings.TrimSpace(q.Value)
	if val == "" {
		return "", nil, lo, hi, invalid("value is empty")
	}
	switch q.By {
	case SubjectVisitor:
		if tid := strings.ToLower(val); trackerVID.MatchString(tid) {
			id, _ := strconv.ParseUint(tid, 16, 64)
			return "visitor_id = ?", []any{id}, lo, hi, nil
		}
		ref, ok := v.keys.decode(keyVisitor, siteID, val)
		if !ok {
			return "", nil, lo, hi, invalid("not a visitor id: enter the 16-character id from the visitor's browser or a visitor key from the visits log")
		}
		if !ref.Persistent { // a cookieless id exists on one UTC day only
			lo, hi = ref.Day.Add(-24*time.Hour), ref.Day.Add(48*time.Hour)
		}
		return "visitor_id = ?", []any{ref.ID}, lo, hi, nil
	case SubjectUserID:
		// A user id is hashed per site, per org while the site shares user ids through cross-site visitors, and, before
		// 0.1.0, per site group. The site may have left the setting, the setting may be off, or its old group may be
		// deleted by now (SEC-07), so the org hash and the hash of every site group id ever issued are tried: the
		// condition is scoped to this site, and an org or group hash can only match its rows if the site shared with it.
		// ponytail: one IN list over all former group ids of the instance (about 70 bytes each); past a few thousand
		// groups it nears ClickHouse's max_query_size: batch the search then.
		groups, err := v.groupIDs(ctx)
		if err != nil {
			return "", nil, lo, hi, err
		}
		hashes := []any{privacy.UserIDHash(v.secret, int64(siteID), val), privacy.OrgUserIDHash(v.secret, int64(orgID), val)}
		for _, g := range groups {
			hashes = append(hashes, privacy.GroupUserIDHash(v.secret, int64(g), val))
		}
		return "user_id IN (?" + strings.Repeat(", ?", len(hashes)-1) + ")", hashes, lo, hi, nil
	case SubjectDimension:
		scope, scopeArgs := eventScope(orgID, []uint32{siteID}, lo, hi)
		d, cond, args, err := v.e.cat.filterSQL(Filter{Dimension: q.Dimension, Op: "eq", Values: []string{val}}, scope, scopeArgs)
		if err == nil && d.visit != "" { // computed per visit: no column to match an action on
			err = invalid("dimension %q is computed per visit and cannot identify a data subject", q.Dimension)
		}
		return cond, args, lo, hi, err
	}
	return "", nil, lo, hi, invalid("by must be visitor_id, user_id or dimension")
}

// FindSubject returns the visits of site siteID that match q.
func (v *VisitLog) FindSubject(ctx context.Context, orgID, siteID uint32, q SubjectQuery) (*Subject, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	cond, args, lo, hi, err := v.subjectCond(ctx, orgID, siteID, q)
	if err != nil {
		return nil, err
	}
	qctx, cancel := v.e.queryContext(ctx)
	defer cancel()
	rows, err := v.e.conn.Query(qctx, "SELECT session_id, any(visitor_id), count(), min(ts), max(ts) FROM events WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts < ? AND session_id IN "+
		"(SELECT session_id FROM events WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts < ? AND "+cond+" AND "+linked+") GROUP BY session_id LIMIT ?",
		append(append([]any{orgID, siteID, lo.Add(-24 * time.Hour), hi, orgID, siteID, lo, hi}, args...), SubjectMaxVisits+1)...)
	if err != nil {
		return nil, fmt.Errorf("subject query: %w", err)
	}
	defer rows.Close()
	out := &Subject{Visits: []Visit{}}
	seen := map[uint64]bool{}
	for rows.Next() {
		var sid, vid, n uint64
		var first, last time.Time
		if err := rows.Scan(&sid, &vid, &n, &first, &last); err != nil {
			return nil, fmt.Errorf("subject scan: %w", err)
		}
		if len(out.SessionIDs) == SubjectMaxVisits {
			out.Truncated = true
			continue
		}
		out.SessionIDs, out.EventCount = append(out.SessionIDs, sid), out.EventCount+n
		out.span(first, last)
		if !seen[vid] {
			seen[vid] = true
			out.VisitorIDs = append(out.VisitorIDs, vid)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("subject rows: %w", err)
	}
	if err := v.visitless(qctx, out, orgID, siteID, lo, hi, cond, args, seen); err != nil {
		return nil, err
	}
	out.VisitCount = len(out.SessionIDs)
	if out.VisitCount == 0 || out.Truncated { // a truncated match is refused anyway
		return out, nil
	}
	out.Visits, err = v.summaries(ctx, orgID, siteID, lo.Add(-24*time.Hour), hi, "has(?, session_id)", []any{out.SessionIDs}, subjectListed)
	return out, err
}

// visitless adds the matching exceptions that joined no visit (session_id 0, design errors §5.3) to out: their event
// ids, count and visitors. More than SubjectMaxVisits of them truncate the subject like visits do.
func (v *VisitLog) visitless(ctx context.Context, out *Subject, orgID, siteID uint32, lo, hi time.Time, cond string, args []any, seen map[uint64]bool) error {
	rows, err := v.e.conn.Query(ctx, "SELECT event_id, visitor_id, ts FROM events WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts < ? AND session_id = 0 AND "+
		cond+" LIMIT ?", append(append([]any{orgID, siteID, lo, hi}, args...), SubjectMaxVisits+1)...)
	if err != nil {
		return fmt.Errorf("subject visitless query: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var vid uint64
		var ts time.Time
		if err := rows.Scan(&id, &vid, &ts); err != nil {
			return fmt.Errorf("subject visitless scan: %w", err)
		}
		if len(out.Visitless) == SubjectMaxVisits {
			out.Truncated = true
			continue
		}
		out.Visitless = append(out.Visitless, id)
		out.span(ts, ts)
		if !seen[vid] {
			seen[vid] = true
			out.VisitorIDs = append(out.VisitorIDs, vid)
		}
	}
	out.VisitlessErrors, out.EventCount = len(out.Visitless), out.EventCount+uint64(len(out.Visitless))
	return rows.Err()
}

// span widens the subject's time window to [first, last].
func (s *Subject) span(first, last time.Time) {
	if s.from.IsZero() || first.Before(s.from) {
		s.from = first
	}
	if last.After(s.to) {
		s.to = last
	}
}

// SubjectEvents returns every action and ecommerce line of sub's visits and its exceptions without a visit (from
// FindSubject, within the times it found them), oldest first; visitless rows have no visit id.
// ponytail: whole result in memory; at SubjectMaxVisits visits that is at most a few hundred thousand rows.
func (v *VisitLog) SubjectEvents(ctx context.Context, orgID, siteID uint32, sub *Subject) ([]SubjectEvent, []SubjectItem, error) {
	sessionIDs, visitless := sub.SessionIDs, sub.Visitless
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	events, items := []SubjectEvent{}, []SubjectItem{}
	if len(sessionIDs) == 0 && len(visitless) == 0 {
		return events, items, nil
	}
	// clickhouse-go binds a time.Time with second precision, so a closed bound at max(ts) of DateTime64(3) rows would
	// drop the last second's rows (DATA-6): bound half-open at whole seconds.
	from, to := sub.from.Truncate(time.Second), sub.to.Truncate(time.Second).Add(time.Second)
	var conds []string
	args := []any{orgID, siteID, from, to}
	if len(sessionIDs) > 0 {
		conds, args = append(conds, "has(?, session_id)"), append(args, sessionIDs)
	}
	if len(visitless) > 0 {
		ids := make([]string, len(visitless))
		for i, id := range visitless {
			ids[i] = id.String()
		}
		conds, args = append(conds, "session_id = 0 AND has(arrayMap(x -> toUUID(x), ?), event_id)"), append(args, ids)
	}
	qctx, cancel := v.e.queryContext(ctx)
	defer cancel()
	starts := map[uint64]time.Time{} // visit start per session: the first row seen (rows are ordered by ts)
	visitKey := func(sid uint64, ts time.Time) string {
		s, ok := starts[sid]
		if !ok {
			s, starts[sid] = ts, ts
		}
		return v.keys.encode(keyVisit, siteID, keyRef{ID: sid, Day: s.Truncate(24 * time.Hour)})
	}
	rows, err := v.e.conn.Query(qctx, `SELECT session_id, ts, type, url, title, referrer, name, value, props, user_id, consent,
 if(channel = 'website', 'other_websites', channel), utm_source, utm_medium, utm_campaign, utm_term, utm_content, country, region, city, device_type, os, browser,
 browser_version, screen, language, toFloat64(revenue), order_id, currency, os_version, device_model
FROM events FINAL WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts < ? AND (`+strings.Join(conds, " OR ")+`) ORDER BY ts, event_id`, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("subject events: %w", err)
	}
	for rows.Next() {
		var (
			e       SubjectEvent
			sid     uint64
			consent uint8
		)
		if err := rows.Scan(&sid, &e.TS, &e.Type, &e.URL, &e.Title, &e.Referrer, &e.Name, &e.Value, &e.Props, &e.UserID,
			&consent, &e.Channel, &e.UTMSource, &e.UTMMedium, &e.UTMCampaign, &e.UTMTerm, &e.UTMContent, &e.Country,
			&e.Region, &e.City, &e.DeviceType, &e.OS, &e.Browser, &e.BrowserVersion, &e.Screen, &e.Language, &e.Revenue,
			&e.OrderID, &e.Currency, &e.OSVersion, &e.DeviceModel); err != nil {
			_ = rows.Close()
			return nil, nil, fmt.Errorf("subject events scan: %w", err)
		}
		e.TS, e.Consent = e.TS.UTC(), consent > 0
		if sid != 0 {
			e.VisitID = visitKey(sid, e.TS)
		}
		events = append(events, e)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("subject events rows: %w", err)
	}
	if len(sessionIDs) == 0 {
		return events, items, nil
	}
	rows, err = v.e.conn.Query(qctx, `SELECT session_id, ts, kind, order_id, sku, name, category, toFloat64(price), quantity, currency
FROM ecommerce_items FINAL WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts < ? AND has(?, session_id) ORDER BY ts, sku`,
		orgID, siteID, from, to, sessionIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("subject items: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			it  SubjectItem
			sid uint64
		)
		if err := rows.Scan(&sid, &it.TS, &it.Kind, &it.OrderID, &it.SKU, &it.Name, &it.Category, &it.Price, &it.Quantity, &it.Currency); err != nil {
			return nil, nil, fmt.Errorf("subject items scan: %w", err)
		}
		it.TS = it.TS.UTC()
		it.VisitID = visitKey(sid, it.TS)
		items = append(items, it)
	}
	return events, items, rows.Err()
}

// UseGroupIDs makes GDPR searches by user id try every site group id up to maxGroupID (the highest ever issued,
// deleted groups included), not only the groups that have members now (SEC-07).
func (v *VisitLog) UseGroupIDs(maxGroupID func(context.Context) (uint32, error)) *VisitLog {
	v.maxGroupID = maxGroupID
	return v
}

// groupIDs returns the former site group ids (before 0.1.0) whose user id hash a search must try: 1 to the highest id
// ever issued (none without UseGroupIDs).
func (v *VisitLog) groupIDs(ctx context.Context) ([]uint32, error) {
	var ids []uint32
	if v.maxGroupID != nil {
		n, err := v.maxGroupID(ctx)
		if err != nil {
			return nil, fmt.Errorf("site group ids: %w", err)
		}
		for g := uint32(1); g <= n; g++ {
			ids = append(ids, g)
		}
	}
	return ids, nil
}
