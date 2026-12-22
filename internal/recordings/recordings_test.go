package recordings

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/event"
)

// memStore is Store in memory: rows in insertion order.
type memStore struct{ rows []event.RecordingChunk }

func (m *memStore) InsertRecordingChunks(_ context.Context, c []event.RecordingChunk) error {
	m.rows = append(m.rows, c...)
	return nil
}

func (m *memStore) RecordingUsage(_ context.Context, org, site uint32, since time.Time, _ []uuid.UUID) (uint64, map[uuid.UUID]uint64, error) {
	var n uint64
	per := map[uuid.UUID]uint64{}
	for _, r := range m.rows {
		if r.OrgID == org && r.SiteID == site {
			per[r.ID] += uint64(r.Bytes)
			if !r.TS.Before(since) {
				n += uint64(r.Bytes)
			}
		}
	}
	return n, per, nil
}

func (m *memStore) RecordingChunks(_ context.Context, org, site uint32, id uuid.UUID) ([]event.RecordingChunk, error) {
	var out []event.RecordingChunk
	for _, r := range m.rows {
		if r.OrgID == org && r.SiteID == site && r.ID == id {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b event.RecordingChunk) int {
		return int(a.Seq)*256 + int(a.Part) - int(b.Seq)*256 - int(b.Part)
	})
	return out, nil
}

func (m *memStore) RecordingObjects(_ context.Context, _, _ uint32, _ []uint64, before time.Time) ([]event.RecordingChunk, error) {
	var out []event.RecordingChunk
	for _, r := range m.rows {
		if len(r.Data) == 0 && (before.IsZero() || r.TS.Before(before)) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memStore) DeleteRecordingChunks(_ context.Context, _, _ uint32, _ []uint64, before time.Time) error {
	m.rows = slices.DeleteFunc(m.rows, func(r event.RecordingChunk) bool { return r.TS.Before(before) })
	return nil
}

type memObjects map[string][]byte

func (o memObjects) Put(_ context.Context, k string, b []byte, _ string) error { o[k] = b; return nil }
func (o memObjects) Delete(_ context.Context, k string) error                  { delete(o, k); return nil }
func (o memObjects) Get(_ context.Context, k string) ([]byte, error) {
	if b, ok := o[k]; ok {
		return b, nil
	}
	return nil, errors.New("no such key")
}

func gz(s string) []byte {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return b.Bytes()
}

func chunk(id uuid.UUID, seq uint16, part, parts uint8, data []byte, at time.Time) event.RecordingChunk {
	return event.RecordingChunk{OrgID: 1, SiteID: 2, ID: id, Seq: seq, Part: part, Parts: parts, Data: data,
		Bytes: uint32(len(data)), TS: at}
}

func TestWriteAndPlay(t *testing.T) {
	now := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	for _, objects := range []memObjects{nil, {}} {
		store := &memStore{}
		s := &Service{Store: store, Now: func() time.Time { return now }, Retention: 24 * time.Hour}
		if objects != nil {
			s.Objects = objects
		}
		id := uuid.New()
		split := gz(`[{"type":2},{"type":3}]`)
		chunks := []event.RecordingChunk{
			chunk(id, 0, 0, 1, gz(`[{"type":4}]`), now),
			chunk(id, 1, 0, 2, split[:10], now), chunk(id, 1, 1, 2, split[10:], now), // one upload in two parts
			chunk(id, 2, 0, 2, gz(`[{"lost":1}]`), now), // its second part never came
			chunk(id, 3, 0, 1, gz(`{"not":"an array"}`), now),
			chunk(id, 4, 0, 1, gz(`[{"type":3,"t":"last"}]`), now),
		}
		if err := s.WriteRecordings(context.Background(), chunks); err != nil {
			t.Fatal(err)
		}
		if objects != nil && (len(objects) != len(chunks) || len(store.rows[0].Data) != 0 || store.rows[0].Bytes == 0) {
			t.Fatalf("object storage: %d objects, row data %d bytes", len(objects), len(store.rows[0].Data))
		}
		var out strings.Builder
		if err := s.WriteEvents(context.Background(), &out, 1, 2, id); err != nil {
			t.Fatal(err)
		}
		if want := `[{"type":4},{"type":2},{"type":3},{"type":3,"t":"last"}]`; out.String() != want {
			t.Errorf("objects %v: events %s, want %s", objects != nil, out.String(), want)
		}
		if err := s.WriteEvents(context.Background(), &out, 1, 3, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("foreign site: %v", err)
		}
		now = now.Add(25 * time.Hour)
		if err := s.Expire(context.Background()); err != nil || len(store.rows) != 0 || len(objects) != 0 {
			t.Errorf("expire: %v, %d rows, %d objects left", err, len(store.rows), len(objects))
		}
	}
}

func TestCaps(t *testing.T) {
	now := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	store := &memStore{}
	s := &Service{Store: store, Now: func() time.Time { return now }, MaxRecordingBytes: 25, MaxSiteDayBytes: 35}
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	ten := make([]byte, 10)
	write := func(cs ...event.RecordingChunk) {
		if err := s.WriteRecordings(context.Background(), cs); err != nil {
			t.Fatal(err)
		}
	}
	write(chunk(a, 0, 0, 1, ten, now), chunk(a, 1, 0, 1, ten, now), chunk(a, 2, 0, 1, ten, now)) // the third is over 25
	write(chunk(b, 0, 0, 1, ten, now), chunk(b, 1, 0, 1, ten, now))                              // the second is over 35 a day
	if len(store.rows) != 3 {
		t.Fatalf("stored %d chunks, want 3", len(store.rows))
	}
	now = now.Add(24 * time.Hour) // a new day: the site cap starts again, the recording cap does not
	write(chunk(a, 3, 0, 1, ten, now), chunk(c, 0, 0, 1, ten, now))
	if len(store.rows) != 4 || store.rows[3].ID != c {
		t.Errorf("stored %d chunks", len(store.rows))
	}
}

// TestDeleteObjectsNeedsVisits: an empty visit list (an empty erasure result) is an error, never the whole site.
func TestDeleteObjectsNeedsVisits(t *testing.T) {
	objects := memObjects{"k": []byte("x")}
	s := &Service{Store: &memStore{rows: []event.RecordingChunk{{OrgID: 1, SiteID: 2, Bytes: 1}}}, Objects: objects}
	if err := s.DeleteObjects(t.Context(), 1, 2, nil); err == nil {
		t.Error("DeleteObjects without visits: no error")
	}
}

// ING-10: the player decompresses at most maxRecordingRaw per recording, so a forged recording of many small gzip
// bombs cannot make one GET stream gigabytes; the uploads before the cut still play.
func TestPlayStopsAtRecordingCap(t *testing.T) {
	now := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	store := &memStore{}
	s := &Service{Store: store, Now: func() time.Time { return now }}
	id := uuid.New()
	bomb := gz(`["` + strings.Repeat("a", maxUploadRaw-4) + `"]`) // decompresses to exactly maxUploadRaw
	chunks := []event.RecordingChunk{chunk(id, 0, 0, 1, gz(`[{"type":4}]`), now)}
	for seq := uint16(1); seq <= maxRecordingRaw/maxUploadRaw+2; seq++ {
		chunks = append(chunks, chunk(id, seq, 0, 1, bomb, now))
	}
	if err := s.WriteRecordings(context.Background(), chunks); err != nil {
		t.Fatal(err)
	}
	n := 0
	if err := s.WriteEvents(context.Background(), writerFunc(func(p []byte) (int, error) { n += len(p); return len(p), nil }), 1, 2, id); err != nil {
		t.Fatal(err)
	}
	if n > maxRecordingRaw {
		t.Errorf("streamed %d bytes, want at most %d", n, maxRecordingRaw)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
