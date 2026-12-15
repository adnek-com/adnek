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

// Session recordings (docs/tracking/recordings.md): metadata of the recording_chunks table (ClickHouse 00025) with
// the visit each recording belongs to. The recorded events themselves are served by recordings.Service, never here.

// RecordingsQuery selects one page of a site's recordings that started in the range, newest first.
type RecordingsQuery struct {
	From, To    string   // YYYY-MM-DD, inclusive
	Timezone    string   // IANA, "" = UTC
	Filters     []Filter // select visits, as in the visits log (device_type, country, a segment …)
	MinDuration int      // seconds; 0 = any
	MinPages    int      // distinct page paths; 0 = any
	Cursor      string   // RecordingList.NextCursor of the previous page
	Limit       int      // default 25, max 100
}

// Recording is one session recording: one browser tab of a consented visitor, possibly over several pages.
type Recording struct {
	ID       string    `json:"id" doc:"Recording id for GET /api/v1/sites/{id}/recordings/{recording_id}."`
	Start    time.Time `json:"start" doc:"When the first upload of the recording arrived."`
	Duration int64     `json:"duration" doc:"Seconds from the first to the last recorded event (the visitor's clock)."`
	Pages    uint64    `json:"pages" doc:"Distinct page paths recorded."`
	Paths    []string  `json:"paths" nullable:"false" doc:"Page paths in the order they were recorded (repeats collapsed, at most 50)."`
	Bytes    uint64    `json:"bytes" doc:"Stored size, compressed."`
	Visit    *Visit    `json:"visit,omitempty" doc:"The visit the recording belongs to (as in the visits log); absent when its events are gone (erased or past retention)."`
}

// RecordingList is one page of recordings, newest first.
type RecordingList struct {
	Recordings []Recording `json:"recordings" nullable:"false"`
	NextCursor string      `json:"next_cursor,omitempty" doc:"Pass as cursor for the next (older) page; absent on the last page."`
}

// recordingsSQL aggregates the chunks of each recording; %[1]s is the extra WHERE condition, %[2]s the HAVING
// condition. One row per seq and part (a retried upload is stored twice until merged); data is never read.
const recordingsSQL = `SELECT recording_id, any(session_id), min(ts) AS r_start, greatest(max(end_ms) - min(start_ms), 0) AS r_dur,
 uniqExact(path) AS r_pages, arraySlice(arrayCompact(arrayMap(x -> x.2, arraySort(groupArray((seq, path))))), 1, 50), sum(bytes)
FROM (SELECT recording_id, session_id, ts, start_ms, end_ms, path, bytes, seq FROM recording_chunks
 WHERE org_id = ? AND site_id = ? AND %[1]s LIMIT 1 BY recording_id, seq, part)
GROUP BY recording_id
HAVING %[2]s
ORDER BY r_start DESC, recording_id DESC
LIMIT ?`

// Recordings returns one page of a site's recordings that started in the range and whose visits match the filters.
func (v *VisitLog) Recordings(ctx context.Context, orgID, siteID uint32, q RecordingsQuery) (*RecordingList, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	limit := q.Limit
	if limit == 0 {
		limit = visitsDefaultLimit
	}
	if limit < 0 || limit > VisitsMaxLimit {
		return nil, invalid("limit must be 1-%d", VisitsMaxLimit)
	}
	if q.MinDuration < 0 || q.MinPages < 0 {
		return nil, invalid("min_duration and min_pages must be >= 0")
	}
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, visitsMaxDays)
	if err != nil {
		return nil, err
	}
	// A recording runs at most a few hours: chunks a day around the range give it its whole start, length and pages.
	where, args := "ts >= ? AND ts < ?", []any{start.Add(-24 * time.Hour), end.Add(24 * time.Hour)}
	if len(q.Filters) > 0 {
		cat := v.e.catalogFor(orgID, Query{})
		conds, condArgs, err := cat.visitConds(orgID, siteID, start, end, q.Filters)
		if err != nil {
			return nil, err
		}
		src, srcArgs := cat.sessionsSource(orgID, []uint32{siteID}, start.Add(-24*time.Hour), end.Add(24*time.Hour), nil, conds, condArgs)
		where += " AND session_id IN (SELECT session_id FROM " + src + ")"
		args = append(args, srcArgs...)
	}
	having, hargs := "r_start >= ? AND r_start < ? AND r_dur >= ? AND r_pages >= ?",
		[]any{start, end, int64(q.MinDuration) * 1000, uint64(q.MinPages)} //nolint:gosec // G115: checked >= 0
	if q.Cursor != "" {
		msText, idText, ok := strings.Cut(q.Cursor, ".")
		ms, err := strconv.ParseInt(msText, 10, 64)
		id, uerr := uuid.Parse(idText)
		if !ok || err != nil || uerr != nil {
			return nil, invalid("cursor is invalid")
		}
		having += " AND (toUnixTimestamp64Milli(r_start) < ? OR (toUnixTimestamp64Milli(r_start) = ? AND recording_id < toUUID(?)))"
		hargs = append(hargs, ms, ms, id.String())
	}
	list, err := v.recordings(ctx, orgID, siteID, where, having, slices.Concat(args, hargs), limit+1)
	if err != nil {
		return nil, err
	}
	out := &RecordingList{Recordings: list}
	if len(list) > limit {
		out.Recordings = list[:limit]
		last := out.Recordings[limit-1]
		out.NextCursor = strconv.FormatInt(last.Start.UnixMilli(), 10) + "." + last.ID
	}
	return out, nil
}

// Recording returns one recording with its visit (ErrVisitNotFound for unknown or foreign ids) and the stored
// visitor id (for the caller's audit pseudonym).
func (v *VisitLog) Recording(ctx context.Context, orgID, siteID uint32, id string) (*Recording, uint64, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	rid, err := uuid.Parse(id)
	if err != nil {
		return nil, 0, ErrVisitNotFound
	}
	list, err := v.recordings(ctx, orgID, siteID, "recording_id = toUUID(?)", "1", []any{rid.String()}, 1)
	if err != nil {
		return nil, 0, err
	}
	if len(list) == 0 {
		return nil, 0, ErrVisitNotFound
	}
	r := list[0]
	var vid uint64
	if r.Visit != nil {
		ref, _ := v.keys.decode(keyVisitor, siteID, r.Visit.VisitorID)
		vid = ref.ID
	}
	return &r, vid, nil
}

// recordings runs recordingsSQL and attaches each recording's visit summary.
func (v *VisitLog) recordings(ctx context.Context, orgID, siteID uint32, where, having string, args []any, limit int) ([]Recording, error) {
	qctx, cancel := v.e.queryContext(ctx)
	defer cancel()
	rows, err := v.e.conn.Query(qctx, fmt.Sprintf(recordingsSQL, where, having), slices.Concat([]any{orgID, siteID}, args, []any{limit})...)
	if err != nil {
		return nil, fmt.Errorf("recordings query: %w", err)
	}
	out := []Recording{}
	sessions := []uint64{}
	var lo, hi time.Time
	for rows.Next() {
		var (
			r   Recording
			rid uuid.UUID
			sid uint64
			dur int64
		)
		if err := rows.Scan(&rid, &sid, &r.Start, &dur, &r.Pages, &r.Paths, &r.Bytes); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("recordings scan: %w", err)
		}
		r.ID, r.Start, r.Duration = rid.String(), r.Start.UTC(), dur/1000
		out, sessions = append(out, r), append(sessions, sid)
		if lo.IsZero() || r.Start.Before(lo) {
			lo = r.Start
		}
		if r.Start.After(hi) {
			hi = r.Start
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("recordings rows: %w", err)
	}
	_ = rows.Close()
	if len(out) == 0 {
		return out, nil
	}
	ids := make([]any, len(sessions))
	for i, s := range sessions {
		ids[i] = s
	}
	// The visit may have started up to a day before its recording (a long visit) and runs on after it.
	visits, err := v.summaries(ctx, orgID, siteID, lo.Add(-24*time.Hour), hi.Add(24*time.Hour),
		"session_id IN ("+placeholders(len(ids))+")", ids, len(ids))
	if err != nil {
		return nil, err
	}
	byKey := map[uint64]*Visit{}
	for i := range visits {
		if ref, ok := v.keys.decode(keyVisit, siteID, visits[i].ID); ok {
			byKey[ref.ID] = &visits[i]
		}
	}
	for i := range out {
		out[i].Visit = byKey[sessions[i]]
	}
	return out, nil
}

// visitRecordings lists the recordings of one visit (VisitDetail.RecordingIDs) within the visit's window.
func (v *VisitLog) visitRecordings(ctx context.Context, orgID, siteID uint32, sessionID uint64, lo, hi time.Time) ([]string, error) {
	qctx, cancel := v.e.queryContext(ctx)
	defer cancel()
	rows, err := v.e.conn.Query(qctx, "SELECT recording_id FROM recording_chunks WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts < ?"+
		" AND session_id = ? GROUP BY recording_id ORDER BY min(ts)", orgID, siteID, lo, hi, sessionID)
	if err != nil {
		return nil, fmt.Errorf("visit recordings: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("visit recordings scan: %w", err)
		}
		out = append(out, id.String())
	}
	return out, rows.Err()
}
