//go:build integration

package semantic_test

import (
	"bytes"
	"compress/gzip"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/recordings"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationRecordings stores recordings through recordings.Service in ClickHouse (no bucket), lists them
// with their visits (visit filters, minimums, paging, scoping), plays one, links it from the visit and erases it with
// the visit (GDPR).
func TestIntegrationRecordings(t *testing.T) {
	ctx := t.Context()
	ctr, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:25.8-alpine",
		tcclickhouse.WithDatabase("adnek"), tcclickhouse.WithUsername("adnek"), tcclickhouse.WithPassword("adnek"))
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	url, err := ctr.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := clickhouse.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	db, err := clickhouse.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	day := time.Now().UTC().Truncate(24 * time.Hour).Add(-24 * time.Hour)
	ymd := day.Format(time.DateOnly)
	visit := func(org, site uint32, sid uint64, at time.Time, country string) event.Event {
		return event.Event{OrgID: org, SiteID: site, Timestamp: at, EventID: uuid.New(), SessionID: sid, VisitorID: sid * 10,
			Consent: true, Type: event.TypePageview, Path: "/", EntryPath: "/", Country: country, DeviceType: "desktop"}
	}
	if err := db.WriteEvents(ctx, []event.Event{visit(1, 1, 11, day.Add(9*time.Hour), "DE"),
		visit(1, 1, 12, day.Add(10*time.Hour), "FR"), visit(2, 1, 21, day.Add(9*time.Hour), "DE")}); err != nil {
		t.Fatal(err)
	}
	gz := func(s string) []byte {
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		_, _ = w.Write([]byte(s))
		_ = w.Close()
		return b.Bytes()
	}
	chunk := func(org uint32, sid uint64, id uuid.UUID, seq uint16, at time.Time, path, events string) event.RecordingChunk {
		d := gz(events)
		return event.RecordingChunk{OrgID: org, SiteID: 1, ID: id, Seq: seq, Parts: 1, SessionID: sid, VisitorID: sid * 10,
			TS: at, Start: at.UnixMilli(), End: at.Add(20 * time.Second).UnixMilli(), Path: path, Data: d, Bytes: uint32(len(d))}
	}
	a, b, foreign := uuid.New(), uuid.New(), uuid.New()
	rec := &recordings.Service{Store: db, Retention: 24 * time.Hour * 30}
	if err := rec.WriteRecordings(ctx, []event.RecordingChunk{
		chunk(1, 11, a, 0, day.Add(9*time.Hour), "/", `[{"type":4,"timestamp":1}]`),
		chunk(1, 11, a, 1, day.Add(9*time.Hour+30*time.Second), "/cart", `[{"type":3,"timestamp":2}]`),
		chunk(1, 12, b, 0, day.Add(10*time.Hour), "/", `[{"type":4,"timestamp":3}]`),
		chunk(2, 21, foreign, 0, day.Add(9*time.Hour), "/", `[{"type":4}]`),
	}); err != nil {
		t.Fatal(err)
	}

	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	vl, err := semantic.NewVisitLog(eng, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	list := func(q semantic.RecordingsQuery) []semantic.Recording {
		t.Helper()
		q.From, q.To = ymd, ymd
		res, err := vl.Recordings(ctx, 1, 1, q)
		if err != nil {
			t.Fatal(err)
		}
		return res.Recordings
	}
	all := list(semantic.RecordingsQuery{})
	if len(all) != 2 || all[0].ID != b.String() || all[1].ID != a.String() {
		t.Fatalf("recordings = %+v", all)
	}
	r := all[1]
	if r.Pages != 2 || strings.Join(r.Paths, " ") != "/ /cart" || r.Duration != 50 || r.Visit == nil || r.Visit.Country != "DE" {
		t.Errorf("recording A = %+v visit %+v", r, r.Visit)
	}
	de, _ := semantic.DefaultCatalog().ParseSegment("country==DE")
	if got := list(semantic.RecordingsQuery{Filters: de}); len(got) != 1 || got[0].ID != a.String() {
		t.Errorf("visit filter: %+v", got)
	}
	if got := list(semantic.RecordingsQuery{MinPages: 2, MinDuration: 30}); len(got) != 1 || got[0].ID != a.String() {
		t.Errorf("minimums: %+v", got)
	}
	page, err := vl.Recordings(ctx, 1, 1, semantic.RecordingsQuery{From: ymd, To: ymd, Limit: 1})
	if err != nil || len(page.Recordings) != 1 || page.NextCursor == "" {
		t.Fatalf("page 1: %+v %v", page, err)
	}
	if next, err := vl.Recordings(ctx, 1, 1, semantic.RecordingsQuery{From: ymd, To: ymd, Limit: 1, Cursor: page.NextCursor}); err != nil ||
		len(next.Recordings) != 1 || next.Recordings[0].ID != a.String() || next.NextCursor != "" {
		t.Fatalf("page 2: %+v %v", next, err)
	}
	if _, _, err := vl.Recording(ctx, 1, 1, foreign.String()); !errors.Is(err, semantic.ErrVisitNotFound) {
		t.Errorf("foreign recording: %v", err)
	}

	var out strings.Builder
	if err := rec.WriteEvents(ctx, &out, 1, 1, a); err != nil || out.String() != `[{"type":4,"timestamp":1},{"type":3,"timestamp":2}]` {
		t.Errorf("events = %s, %v", out.String(), err)
	}
	detail, _, err := vl.Visit(ctx, 1, 1, r.Visit.ID)
	if err != nil || len(detail.RecordingIDs) != 1 || detail.RecordingIDs[0] != a.String() {
		t.Fatalf("visit recording ids: %+v %v", detail, err)
	}

	if err := db.DeleteVisits(ctx, 1, 1, []uint64{11}, nil, nil); err != nil { // GDPR erasure
		t.Fatal(err)
	}
	if err := rec.WriteEvents(ctx, &out, 1, 1, a); !errors.Is(err, recordings.ErrNotFound) {
		t.Errorf("erased recording still plays: %v", err)
	}
	if got := list(semantic.RecordingsQuery{}); len(got) != 1 || got[0].ID != b.String() {
		t.Errorf("after erasure: %+v", got)
	}
}
