package ingest

import (
	"context"
	"fmt"
	"net/url"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/session"
)

// RecordingWriter stores session recording chunks (recordings.Writer: size caps, object storage or ClickHouse).
type RecordingWriter interface {
	WriteRecordings(ctx context.Context, chunks []event.RecordingChunk) error
}

// StoreRecordings hands session recording uploads to rw; without it they are dropped.
func (w *Worker) StoreRecordings(rw RecordingWriter) *Worker {
	w.recordings = rw
	return w
}

// recording gives a recording upload its visit: the visitor's current visit in the session store, like any other
// action of the visitor, so the recording links to the visit it belongs to.
// ponytail: an upload that arrives when the visit has already ended (more than the session timeout without an event,
// but the visitor kept moving the mouse) opens a visit with only the page path as attribution; the recorder sends
// nothing after 29 idle minutes, like the heartbeat, so this needs a page left open and in use for that long.
func (w *Worker) recording(ctx context.Context, r event.Raw) (event.RecordingChunk, error) {
	c := *r.Recording
	path := ""
	if u, err := url.Parse(r.URL); err == nil {
		path = u.EscapedPath()
	}
	s, err := w.s.Session(ctx, r.SiteID, r.VisitorID, r.Timestamp, session.Attribution{EntryPath: path})
	if err != nil {
		return c, fmt.Errorf("assign session: %w", err)
	}
	c.OrgID, c.SiteID, c.SessionID, c.VisitorID, c.TS, c.Path = r.OrgID, r.SiteID, s.ID, r.VisitorID, r.Timestamp, path
	c.Bytes = uint32(len(c.Data)) //nolint:gosec // G115: bounded by the collector's body limit
	return c, nil
}

func (w *Worker) writeRecordings(ctx context.Context, recs []event.RecordingChunk) error {
	if len(recs) == 0 || w.recordings == nil {
		return nil
	}
	if err := w.recordings.WriteRecordings(ctx, recs); err != nil {
		return fmt.Errorf("write %d recording chunks: %w", len(recs), err)
	}
	return nil
}
