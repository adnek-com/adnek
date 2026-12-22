package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/event"
)

// InsertRecordingChunks stores session recording chunks (ClickHouse 00025); Data may be empty (object storage).
func (db *DB) InsertRecordingChunks(ctx context.Context, chunks []event.RecordingChunk) error {
	if len(chunks) == 0 {
		return nil
	}
	batch, err := db.Conn.PrepareBatch(ctx, "INSERT INTO recording_chunks (org_id, site_id, recording_id, seq, part, parts,"+
		" session_id, visitor_id, ts, start_ms, end_ms, path, bytes, data)")
	if err != nil {
		return fmt.Errorf("write recording chunks: prepare: %w", err)
	}
	defer batch.Close()
	for _, c := range chunks {
		if err := batch.Append(c.OrgID, c.SiteID, c.ID, c.Seq, c.Part, c.Parts, c.SessionID, c.VisitorID, c.TS, c.Start,
			c.End, c.Path, c.Bytes, string(c.Data)); err != nil {
			return fmt.Errorf("write recording chunks: append: %w", err)
		}
	}
	if err := batch.Send(); err != nil {
		return fmt.Errorf("write recording chunks: send: %w", err)
	}
	return nil
}

// RecordingUsage returns the bytes a site stored since a time and the bytes stored so far per recording of ids
// (the writer's caps). A retried upload counts twice until merged: the caps err on the strict side.
func (db *DB) RecordingUsage(ctx context.Context, orgID, siteID uint32, since time.Time, ids []uuid.UUID) (uint64, map[uuid.UUID]uint64, error) {
	var site uint64
	if err := db.Conn.QueryRow(ctx, "SELECT sum(bytes) FROM recording_chunks WHERE org_id = ? AND site_id = ? AND ts >= ?",
		orgID, siteID, since).Scan(&site); err != nil {
		return 0, nil, fmt.Errorf("recording usage of site: %w", err)
	}
	per := map[uuid.UUID]uint64{}
	rows, err := db.Conn.Query(ctx, "SELECT recording_id, sum(bytes) FROM recording_chunks WHERE org_id = ? AND site_id = ?"+
		" AND has(arrayMap(x -> toUUID(x), ?), recording_id) GROUP BY recording_id", orgID, siteID, uuidStrings(ids))
	if err != nil {
		return 0, nil, fmt.Errorf("recording usage: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var n uint64
		if err := rows.Scan(&id, &n); err != nil {
			return 0, nil, fmt.Errorf("recording usage: scan: %w", err)
		}
		per[id] = n
	}
	return site, per, rows.Err()
}

// RecordingChunks returns the chunks of one recording in order (seq, part), one row per seq and part, with their
// data (empty when it lives in object storage); none for unknown or foreign recordings.
func (db *DB) RecordingChunks(ctx context.Context, orgID, siteID uint32, id uuid.UUID) ([]event.RecordingChunk, error) {
	rows, err := db.Conn.Query(ctx, "SELECT seq, part, parts, data FROM recording_chunks"+
		" WHERE org_id = ? AND site_id = ? AND recording_id = toUUID(?) ORDER BY seq, part LIMIT 1 BY seq, part", orgID, siteID, id.String())
	if err != nil {
		return nil, fmt.Errorf("recording chunks: %w", err)
	}
	defer rows.Close()
	var out []event.RecordingChunk
	for rows.Next() {
		c := event.RecordingChunk{OrgID: orgID, SiteID: siteID, ID: id}
		var data string
		if err := rows.Scan(&c.Seq, &c.Part, &c.Parts, &data); err != nil {
			return nil, fmt.Errorf("recording chunks: scan: %w", err)
		}
		c.Data = []byte(data)
		out = append(out, c)
	}
	return out, rows.Err()
}

// recordingWhere selects chunks of three shapes only: every org's chunks before a time (orgID 0, siteID 0, sessionIDs
// nil: expiry), a site's chunks (sessionIDs nil: site deletion) or the chunks of some of its visits (GDPR erasure).
// Anything else (an unset org or site, an empty visit list) is a caller mistake and selects nothing: an error.
func recordingWhere(orgID, siteID uint32, sessionIDs []uint64, before time.Time) (string, []any, error) {
	switch {
	case orgID == 0 && (siteID != 0 || sessionIDs != nil || before.IsZero()):
		return "", nil, errors.New("recording chunks: every organization only before a time (expiry)")
	case orgID != 0 && siteID == 0:
		return "", nil, errors.New("recording chunks: an organization needs a site")
	case sessionIDs != nil && len(sessionIDs) == 0:
		return "", nil, errors.New("recording chunks: an empty visit list")
	}
	var (
		conds []string
		args  []any
	)
	if orgID != 0 {
		conds, args = append(conds, "org_id = ?"), append(args, orgID)
	}
	if siteID != 0 {
		conds, args = append(conds, "site_id = ?"), append(args, siteID)
	}
	if sessionIDs != nil {
		conds, args = append(conds, "has(?, session_id)"), append(args, sessionIDs)
	}
	if !before.IsZero() {
		conds, args = append(conds, "ts < ?"), append(args, before)
	}
	return strings.Join(conds, " AND "), args, nil
}

// RecordingObjects lists the chunks whose data lives in object storage (empty data column), for deletion before
// their rows go (recordingWhere selects them).
func (db *DB) RecordingObjects(ctx context.Context, orgID, siteID uint32, sessionIDs []uint64, before time.Time) ([]event.RecordingChunk, error) {
	where, args, err := recordingWhere(orgID, siteID, sessionIDs, before)
	if err != nil {
		return nil, err
	}
	rows, err := db.Conn.Query(ctx, "SELECT DISTINCT org_id, site_id, recording_id, seq, part FROM recording_chunks WHERE "+
		where+" AND bytes > 0 AND empty(data)", args...)
	if err != nil {
		return nil, fmt.Errorf("recording objects: %w", err)
	}
	defer rows.Close()
	var out []event.RecordingChunk
	for rows.Next() {
		var c event.RecordingChunk
		if err := rows.Scan(&c.OrgID, &c.SiteID, &c.ID, &c.Seq, &c.Part); err != nil {
			return nil, fmt.Errorf("recording objects: scan: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DeleteRecordingChunks deletes the rows recordingWhere selects (lightweight DELETE, masked at once); it counts them
// first, so the hourly expiry creates no mutation when nothing is due.
func (db *DB) DeleteRecordingChunks(ctx context.Context, orgID, siteID uint32, sessionIDs []uint64, before time.Time) error {
	where, args, err := recordingWhere(orgID, siteID, sessionIDs, before)
	if err != nil {
		return err
	}
	var n uint64
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM recording_chunks WHERE "+where, args...).Scan(&n); err != nil || n == 0 {
		if err != nil {
			return fmt.Errorf("count recording chunks: %w", err)
		}
		return nil
	}
	if err := db.Conn.Exec(ctx, "DELETE FROM recording_chunks WHERE "+where, args...); err != nil {
		return fmt.Errorf("delete recording chunks: %w", err)
	}
	return nil
}

// uuidStrings binds UUIDs as strings (ClickHouse arrays of UUID need toUUID).
func uuidStrings(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}
