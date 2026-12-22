// Package recordings stores and serves session recordings (docs/tracking/recordings.md): the chunks adnek-rec.js
// uploads arrive through the collector and the queue; ingest gives them their visit and hands them to Service, which
// applies the size caps and keeps the data in object storage (S3-compatible, when configured) or in ClickHouse.
// Service also streams a recording to the player, deletes objects before their rows go (GDPR erasure, site
// deletion) and expires old recordings.
package recordings

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/adnek-com/adnek/internal/event"
)

// Store holds the chunk rows (storage/clickhouse, ClickHouse 00025).
type Store interface {
	InsertRecordingChunks(ctx context.Context, chunks []event.RecordingChunk) error
	RecordingUsage(ctx context.Context, orgID, siteID uint32, since time.Time, ids []uuid.UUID) (uint64, map[uuid.UUID]uint64, error)
	RecordingChunks(ctx context.Context, orgID, siteID uint32, id uuid.UUID) ([]event.RecordingChunk, error)
	RecordingObjects(ctx context.Context, orgID, siteID uint32, sessionIDs []uint64, before time.Time) ([]event.RecordingChunk, error)
	DeleteRecordingChunks(ctx context.Context, orgID, siteID uint32, sessionIDs []uint64, before time.Time) error
}

// Objects is an S3-compatible bucket (export.Bucket).
type Objects interface {
	Put(ctx context.Context, key string, body []byte, contentType string) error
	Get(ctx context.Context, key string) ([]byte, error)
	Delete(ctx context.Context, key string) error
}

// ErrNotFound is returned for unknown, foreign or expired recordings.
var ErrNotFound = errors.New("recording not found")

// maxUploadRaw bounds one decompressed upload in the player (a zip bomb stops there), maxRecordingRaw all uploads of
// one recording together: a forged recording of many small bombs stops there, the uploads before it still play.
const (
	maxUploadRaw    = 32 << 20
	maxRecordingRaw = 128 << 20
)

var droppedTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "adnek_recordings_dropped_total",
	Help: "Session recording chunks dropped by the worker by reason (recording_cap|site_day_cap).",
}, []string{"reason"})

// Service is the recording store. Objects nil keeps the data in ClickHouse.
type Service struct {
	Store   Store
	Objects Objects
	// MaxRecordingBytes and MaxSiteDayBytes cap the compressed bytes of one recording and of one site per UTC day;
	// chunks over a cap are dropped (adnek_recordings_dropped_total). 0 = no cap.
	MaxRecordingBytes, MaxSiteDayBytes uint64
	// Retention is how long recordings are kept (Expire); 0 keeps them.
	Retention time.Duration
	Log       *slog.Logger
	Now       func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

type siteKey struct{ org, site uint32 }

// WriteRecordings implements ingest.RecordingWriter: it drops chunks over the caps, moves the data of the others to
// object storage (if configured) and stores their rows. A retried batch rewrites the same objects and rows
// (same keys; rows collapse on merge).
func (s *Service) WriteRecordings(ctx context.Context, chunks []event.RecordingChunk) error {
	bySite := map[siteKey][]int{}
	for i, c := range chunks {
		k := siteKey{c.OrgID, c.SiteID}
		bySite[k] = append(bySite[k], i)
	}
	day := s.now().UTC().Truncate(24 * time.Hour)
	keep := make([]event.RecordingChunk, 0, len(chunks))
	for k, idx := range bySite {
		ids := make([]uuid.UUID, 0, len(idx))
		for _, i := range idx {
			ids = append(ids, chunks[i].ID)
		}
		site, per, err := s.Store.RecordingUsage(ctx, k.org, k.site, day, ids)
		if err != nil {
			return err
		}
		for _, i := range idx {
			c, n := chunks[i], uint64(chunks[i].Bytes)
			switch {
			case s.MaxSiteDayBytes > 0 && site+n > s.MaxSiteDayBytes:
				droppedTotal.WithLabelValues("site_day_cap").Inc()
				continue
			case s.MaxRecordingBytes > 0 && per[c.ID]+n > s.MaxRecordingBytes:
				droppedTotal.WithLabelValues("recording_cap").Inc()
				continue
			}
			site, per[c.ID] = site+n, per[c.ID]+n
			if s.Objects != nil {
				if err := s.Objects.Put(ctx, c.RecordingObjectKey(), c.Data, "application/octet-stream"); err != nil {
					return fmt.Errorf("store recording object: %w", err)
				}
				c.Data = nil
			}
			keep = append(keep, c)
		}
	}
	return s.Store.InsertRecordingChunks(ctx, keep)
}

// WriteEvents streams a recording's rrweb events to w as one JSON array, upload by upload. An upload with a part
// missing, or one that does not decompress to a JSON array (truncated, foreign data), is skipped, so the rest still
// plays. ErrNotFound when the recording has no chunks (nothing is written then).
func (s *Service) WriteEvents(ctx context.Context, w io.Writer, orgID, siteID uint32, id uuid.UUID) error {
	chunks, err := s.Store.RecordingChunks(ctx, orgID, siteID, id)
	if err != nil {
		return err
	}
	if len(chunks) == 0 {
		return ErrNotFound
	}
	sep, total := "[", 0
	for i := 0; i < len(chunks); {
		j := i
		for j < len(chunks) && chunks[j].Seq == chunks[i].Seq {
			j++
		}
		events, n, err := s.upload(ctx, chunks[i:j])
		i = j
		if total += n; total > maxRecordingRaw {
			s.log().Debug("recording cut", "recording", id, "bytes", total)
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.log().Debug("recording upload skipped", "recording", id, "err", err)
			continue
		}
		if _, err := io.WriteString(w, sep); err != nil {
			return err
		}
		if _, err := w.Write(events); err != nil {
			return err
		}
		sep = ","
	}
	if sep == "[" {
		_, err = w.Write([]byte("[]"))
		return err
	}
	_, err = w.Write([]byte("]"))
	return err
}

// upload joins the parts of one upload (one seq), decompresses them and returns the events without the enclosing
// brackets (nil for an empty array), and how many bytes it decompressed (also on an error).
func (s *Service) upload(ctx context.Context, parts []event.RecordingChunk) ([]byte, int, error) {
	if len(parts) != int(parts[0].Parts) {
		return nil, 0, fmt.Errorf("upload %d: %d of %d parts", parts[0].Seq, len(parts), parts[0].Parts)
	}
	var gz bytes.Buffer
	for i, p := range parts {
		if int(p.Part) != i {
			return nil, 0, fmt.Errorf("upload %d: part %d missing", p.Seq, i)
		}
		data := p.Data
		if len(data) == 0 && s.Objects != nil {
			var err error
			if data, err = s.Objects.Get(ctx, p.RecordingObjectKey()); err != nil {
				return nil, 0, fmt.Errorf("upload %d: %w", p.Seq, err)
			}
		}
		gz.Write(data)
	}
	zr, err := gzip.NewReader(&gz)
	if err != nil {
		return nil, 0, err
	}
	raw, err := io.ReadAll(io.LimitReader(zr, maxUploadRaw+1))
	n := len(raw)
	switch {
	case err != nil:
		return nil, n, err
	case n > maxUploadRaw:
		return nil, n, errors.New("upload too large")
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) < 2 || raw[0] != '[' || raw[len(raw)-1] != ']' || !json.Valid(raw) {
		return nil, n, errors.New("upload is no JSON array")
	}
	inner := bytes.TrimSpace(raw[1 : len(raw)-1])
	if len(inner) == 0 {
		return nil, n, errors.New("empty upload")
	}
	return inner, n, nil
}

// DeleteObjects deletes the objects of the chunks of some of a site's visits before their rows go (GDPR erasure); an
// empty list is an error, never the whole site (DeleteSiteObjects). Nothing to do without object storage.
func (s *Service) DeleteObjects(ctx context.Context, orgID, siteID uint32, sessionIDs []uint64) error {
	if len(sessionIDs) == 0 {
		return errors.New("recordings: no visits to delete")
	}
	return s.deleteSelected(ctx, orgID, siteID, sessionIDs)
}

// DeleteSiteObjects deletes the objects of every chunk of a site before its rows go (site deletion).
func (s *Service) DeleteSiteObjects(ctx context.Context, orgID, siteID uint32) error {
	return s.deleteSelected(ctx, orgID, siteID, nil)
}

func (s *Service) deleteSelected(ctx context.Context, orgID, siteID uint32, sessionIDs []uint64) error {
	if s.Objects == nil {
		return nil
	}
	list, err := s.Store.RecordingObjects(ctx, orgID, siteID, sessionIDs, time.Time{})
	if err != nil {
		return err
	}
	return s.deleteObjects(ctx, list)
}

// deleteObjects deletes each chunk's object.
// ponytail: one DELETE request per object; switch to the S3 multi-object delete (1000 keys per request) if expiry
// runs take too long at high recording volumes.
func (s *Service) deleteObjects(ctx context.Context, list []event.RecordingChunk) error {
	for _, c := range list {
		if err := s.Objects.Delete(ctx, c.RecordingObjectKey()); err != nil {
			return fmt.Errorf("delete recording object: %w", err)
		}
	}
	return nil
}

// Expire deletes recordings older than Retention (objects first, then rows). The retention job calls it hourly; a
// failure leaves the rows, so the next run retries the objects.
func (s *Service) Expire(ctx context.Context) error {
	if s.Retention <= 0 {
		return nil
	}
	before := s.now().Add(-s.Retention)
	if s.Objects != nil {
		list, err := s.Store.RecordingObjects(ctx, 0, 0, nil, before)
		if err != nil {
			return err
		}
		if err := s.deleteObjects(ctx, list); err != nil {
			return err
		}
	}
	return s.Store.DeleteRecordingChunks(ctx, 0, 0, nil, before)
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}
