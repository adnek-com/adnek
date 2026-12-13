package ingest

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/session"
)

type fakeRecordings struct{ chunks []event.RecordingChunk }

func (f *fakeRecordings) WriteRecordings(_ context.Context, c []event.RecordingChunk) error {
	f.chunks = append(f.chunks, c...)
	return nil
}

func TestRecordingJoinsVisit(t *testing.T) {
	wr, recs := &fakeWriter{}, &fakeRecordings{}
	w := NewWorker(wr, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, slog.New(slog.NewTextHandler(io.Discard, nil))).
		StoreRecordings(recs)
	t0 := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	pv := raw(1, 7, t0, "https://shop.de/")
	rec := raw(1, 7, t0.Add(5*time.Second), "https://shop.de/cart")
	rec.OrgID, rec.Type = 9, event.TypeRecording
	rec.Recording = &event.RecordingChunk{ID: uuid.New(), Seq: 1, Parts: 1, Data: []byte("\x1f\x8b..")}
	if err := handle(w, []event.Raw{rec, pv}); err != nil {
		t.Fatal(err)
	}
	if len(wr.events) != 1 || len(recs.chunks) != 1 {
		t.Fatalf("events %d, chunks %d: a recording is no event row", len(wr.events), len(recs.chunks))
	}
	c := recs.chunks[0]
	if c.SessionID != wr.events[0].SessionID || c.SessionID == 0 || c.Path != "/cart" || c.OrgID != 9 || c.Bytes != 4 ||
		c.VisitorID != 7 || !c.TS.Equal(t0.Add(5*time.Second)) {
		t.Errorf("chunk = %+v, visit %d", c, wr.events[0].SessionID)
	}
}
