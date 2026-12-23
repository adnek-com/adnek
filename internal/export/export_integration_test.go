//go:build integration

// External test package: it wires the real Postgres and ClickHouse stores and an S3-compatible bucket (SeaweedFS).
package export_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/export"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

const (
	s3User    = "adnekexport"
	s3Secret  = "adnek-s3-secret"
	emptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// TestIntegrationExport covers the raw rows end to end: keyset paging of Engine.RawEvents across days, equal
// timestamps and redelivered rows, visitor-level fields only on request, and the daily job writing both files per
// website or app into a real S3-compatible bucket (SeaweedFS, SigV4), recording a refused upload and retrying it.
func TestIntegrationExport(t *testing.T) {
	ctx := authz.System(t.Context()) // seeding and the job act as the operator (every org, row-level security)
	pgc, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("adnek"), tcpostgres.WithUsername("adnek"), tcpostgres.WithPassword("adnek"),
		tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, pgc)
	if err != nil {
		t.Fatal(err)
	}
	chc, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:25.8-alpine",
		tcclickhouse.WithDatabase("adnek"), tcclickhouse.WithUsername("adnek"), tcclickhouse.WithPassword("adnek"))
	testcontainers.CleanupContainer(t, chc)
	if err != nil {
		t.Fatal(err)
	}
	s3c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{Started: true,
		ContainerRequest: testcontainers.ContainerRequest{
			Image: "chrislusf/seaweedfs:3.97",
			Cmd:   []string{"server", "-dir=/data", "-s3", "-s3.config=/etc/seaweedfs/s3.json", "-master.volumeSizeLimitMB=64", "-volume.max=10"},
			Files: []testcontainers.ContainerFile{{ContainerFilePath: "/etc/seaweedfs/s3.json", FileMode: 0o644, Reader: strings.NewReader(
				`{"identities":[{"name":"adnek","credentials":[{"accessKey":"` + s3User + `","secretKey":"` + s3Secret + `"}],"actions":["Admin","Read","Write","List"]}]}`)}},
			ExposedPorts: []string{"8333/tcp"},
			WaitingFor:   wait.ForListeningPort("8333/tcp").WithStartupTimeout(2 * time.Minute),
		}})
	testcontainers.CleanupContainer(t, s3c)
	if err != nil {
		t.Fatal(err)
	}
	host, _ := s3c.Host(ctx)
	port, _ := s3c.MappedPort(ctx, "8333/tcp")
	endpoint := "http://" + host + ":" + port.Port()
	pgURL, _ := pgc.ConnectionString(ctx, "sslmode=disable")
	chURL, _ := chc.ConnectionString(ctx)
	if err := postgres.Migrate(ctx, pgURL); err != nil {
		t.Fatal(err)
	}
	if err := clickhouse.Migrate(ctx, chURL); err != nil {
		t.Fatal(err)
	}
	pg, err := postgres.Open(ctx, pgURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	ch, err := clickhouse.Open(ctx, chURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ch.Close() })
	s3 := func(method, path string) (int, []byte) { // a signed request with an empty body
		r, _ := http.NewRequestWithContext(ctx, method, endpoint+path, nil)
		export.Sign(r, emptyHash, s3User, s3Secret, "us-east-1", "s3", time.Now())
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			return 0, []byte(err.Error())
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	for i := 0; ; i++ { // the S3 gateway answers once the master and a volume server are up
		code, b := s3(http.MethodPut, "/raw")
		if code == http.StatusOK {
			break
		}
		if i == 60 {
			t.Fatalf("create bucket = %d %s", code, b)
		}
		time.Sleep(time.Second)
	}

	// Seed: org 1 with website A (visitor log on) and app B (visitor log off), another org with one website.
	org, _ := pg.CreateOrg(ctx, "Acme")
	a, _ := pg.CreateSite(ctx, org.ID, "A", "a.example", "", "")
	b, _ := pg.CreateSite(ctx, org.ID, "B", "b.example", "", "")
	other, _ := pg.CreateOrg(ctx, "Other")
	o, _ := pg.CreateSite(ctx, other.ID, "O", "o.example", "", "")
	if _, err := pg.Pool.Exec(ctx, "UPDATE sites SET visitor_log_enabled = false WHERE id = $1", int32(b.ID)); err != nil {
		t.Fatal(err)
	}
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1) // yesterday, due today
	prev := day.AddDate(0, 0, -1)
	ev := func(siteID uint32, orgID uint32, ts time.Time, sid, vid uint64, path string) event.Event {
		return event.Event{OrgID: orgID, SiteID: siteID, Timestamp: ts, EventID: uuid.New(), SessionID: sid, VisitorID: vid,
			Type: event.TypePageview, URL: "https://a.example" + path, Path: path, EntryPath: path, Channel: "direct",
			Country: "DE", Props: map[string]string{"plan": "pro"}}
	}
	tie := day.Add(time.Second) // two events in the same millisecond: the event id decides
	consented := ev(a.ID, org.ID, tie, 1, 0xaa, "/b")
	consented.Consent, consented.UserID = true, "uhash"
	evs := []event.Event{
		ev(a.ID, org.ID, day.Add(-500*time.Millisecond), 1, 0xaa, "/a"), // the day before, same visit
		consented, ev(a.ID, org.ID, tie, 1, 0xaa, "/c"),
		ev(a.ID, org.ID, day.Add(10*time.Hour), 2, 0xbb, "/d"), ev(a.ID, org.ID, day.Add(10*time.Hour+time.Second), 2, 0xbb, "/e"),
		ev(a.ID, org.ID, day.Add(10*time.Hour+2*time.Second), 2, 0xbb, "/f"), ev(a.ID, org.ID, day.Add(10*time.Hour+3*time.Second), 2, 0xbb, "/g"),
		ev(b.ID, org.ID, day.Add(12*time.Hour), 3, 0xcc, "/app"),
		ev(o.ID, other.ID, day.Add(12*time.Hour), 4, 0xdd, "/other"),
	}
	if err := ch.WriteEvents(ctx, evs); err != nil {
		t.Fatal(err)
	}
	// A redelivery in another batch: stored twice until a merge, exported once.
	if err := ch.WriteEvents(ctx, []event.Event{evs[3], ev(o.ID, other.ID, day.Add(13*time.Hour), 5, 0xee, "/x")}); err != nil {
		t.Fatal(err)
	}

	eng := semantic.NewEngine(ch.Conn, semantic.DefaultCatalog(), time.Minute)

	// Paging: 7 events of site A over two days, pages of 3, in (ts, id) order, each once, no visitor-level fields.
	var got []semantic.RawEvent
	pages, cursor := 0, ""
	for {
		page, err := eng.RawEvents(ctx, org.ID, a.ID, semantic.RawEventsQuery{From: prev.Format(time.DateOnly),
			To: day.Format(time.DateOnly), Cursor: cursor, Limit: 3})
		if err != nil {
			t.Fatal(err)
		}
		got, pages = append(got, page.Events...), pages+1
		if cursor = page.NextCursor; cursor == "" || pages > 5 {
			break
		}
	}
	paths := []string{}
	for _, e := range got {
		paths = append(paths, e.Path)
		if e.VisitorID != nil || e.UserID != nil || e.SiteID != a.ID {
			t.Errorf("event %s: visitor %v user %v site %d, want no visitor-level fields", e.Path, e.VisitorID, e.UserID, e.SiteID)
		}
	}
	if pages != 3 || len(got) != 7 || paths[0] != "/a" || !slices.Equal(paths[3:], []string{"/d", "/e", "/f", "/g"}) ||
		!slices.Contains(paths[1:3], "/b") || !slices.Contains(paths[1:3], "/c") {
		t.Fatalf("paged %d pages: %v", pages, paths)
	}
	if got[0].VisitID != "0000000000000001" || got[0].Props["plan"] != "pro" || got[0].Channel != "direct" || got[0].TS.Location() != time.UTC {
		t.Errorf("first event = %+v", got[0])
	}
	page, err := eng.RawEvents(ctx, org.ID, a.ID, semantic.RawEventsQuery{From: day.Format(time.DateOnly), To: day.Format(time.DateOnly), VisitorIDs: true})
	if err != nil || len(page.Events) != 6 {
		t.Fatalf("one day with visitor ids = %v, %v", page, err)
	}
	for _, e := range page.Events {
		if e.ID == consented.EventID.String() && (e.VisitorID == nil || *e.VisitorID != "00000000000000aa" || *e.UserID != "uhash" || !e.Consent) {
			t.Errorf("consented event = %+v", e)
		}
	}
	if _, err := eng.RawEvents(ctx, org.ID, a.ID, semantic.RawEventsQuery{From: day.Format(time.DateOnly), To: day.Format(time.DateOnly), Cursor: "x.y"}); !errors.Is(err, semantic.ErrInvalidQuery) {
		t.Errorf("bad cursor = %v", err)
	}
	if _, err := eng.RawEvents(ctx, org.ID, a.ID, semantic.RawEventsQuery{From: "2026-01-01", To: "2026-03-01"}); !errors.Is(err, semantic.ErrInvalidQuery) {
		t.Errorf("60 days = %v, want the 31-day cap", err)
	}

	// The job: a wrong key fails and is recorded; with the right key both files of both sites are written.
	sealer, _ := iam.NewSealer(bytes.Repeat([]byte{7}, 32))
	svc := &export.Service{Store: pg, Sealer: sealer, AllowPrivate: true}
	in := export.Input{Enabled: true, Endpoint: endpoint, Bucket: "raw", Prefix: "adnek/", AccessKeyID: s3User, Secret: "wrong", VisitorIDs: true}
	// The owners' mail says "set up" or "changed" by this: equal timestamps only on insert.
	if d, err := svc.Save(ctx, org.ID, in); err != nil || !d.CreatedAt.Equal(d.UpdatedAt) {
		t.Fatalf("first save = %+v, %v", d, err)
	}
	job := &export.Job{Svc: svc, Data: eng, HTTP: &http.Client{Timeout: time.Minute}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return day.Add(27 * time.Hour) }}
	if ran, err := job.RunOnce(ctx); !ran || err != nil {
		t.Fatalf("run = %v %v", ran, err)
	}
	_, runs, err := svc.Get(ctx, org.ID)
	if err != nil || len(runs) != 1 || runs[0].OK || !strings.Contains(runs[0].Error, "bucket answered 403") {
		t.Fatalf("failed run = %+v, %v", runs, err)
	}
	in.Secret = s3Secret
	if d, err := svc.Save(ctx, org.ID, in); err != nil || d.CreatedAt.Equal(d.UpdatedAt) {
		t.Fatalf("second save = %+v, %v", d, err)
	}
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	_, runs, _ = svc.Get(ctx, org.ID)
	if len(runs) != 2 || !runs[0].OK || !runs[1].OK {
		t.Fatalf("runs = %+v", runs)
	}
	for _, r := range runs {
		if want := map[uint32][3]int64{a.ID: {6, 1, 2}, b.ID: {1, 1, 1}}[r.SiteID]; r.Events != want[0] || r.Visits != want[1] || int64(r.Attempts) != want[2] {
			t.Errorf("run of site %d = %+v, want events, visits, attempts %v", r.SiteID, r, want)
		}
	}
	read := func(siteID uint32, name string) []map[string]any {
		code, raw := s3(http.MethodGet, "/raw/"+export.ObjectKey("adnek", siteID, day, name))
		if code != http.StatusOK {
			t.Fatalf("get %s of site %d = %d %s", name, siteID, code, raw)
		}
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		var out []map[string]any
		dec := json.NewDecoder(zr)
		for dec.More() {
			var m map[string]any
			if err := dec.Decode(&m); err != nil {
				t.Fatal(err)
			}
			out = append(out, m)
		}
		return out
	}
	aEvents, aVisits, bEvents := read(a.ID, "events"), read(a.ID, "visits"), read(b.ID, "events")
	if len(aEvents) != 6 || aEvents[0]["visitor_id"] != "00000000000000aa" || len(aVisits) != 1 || aVisits[0]["id"] != "0000000000000002" ||
		aVisits[0]["visitor_id"] != "00000000000000bb" || aVisits[0]["entry_path"] != "/d" {
		t.Errorf("site A files: events %v, visits %v", aEvents, aVisits)
	}
	if len(bEvents) != 1 || bEvents[0]["visitor_id"] != nil || bEvents[0]["user_id"] != nil {
		t.Errorf("site B (visitor log off) events = %v, want no visitor-level fields", bEvents)
	}
	// Done days are not written again; the other org has no destination.
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, runs2, _ := svc.Get(ctx, org.ID); len(runs2) != 2 || runs2[0].Attempts != runs[0].Attempts {
		t.Errorf("second run changed %+v", runs2)
	}
	if code, _ := s3(http.MethodGet, "/raw/"+export.ObjectKey("adnek", o.ID, day, "events")); code != http.StatusNotFound {
		t.Errorf("other org's file = %d, want 404", code)
	}
	// A tenant sees only its own destination (row-level security).
	if _, _, err := svc.Get(authz.WithTenant(t.Context(), other.ID), org.ID); !errors.Is(err, export.ErrNotConfigured) {
		t.Errorf("org A's destination read as org B = %v", err)
	}
	// Key rotation re-seals the stored secret.
	if n, err := pg.ResealSecrets(ctx, func(v []byte, _ string) ([]byte, bool, error) { return v, true, nil }); err != nil || n < 1 {
		t.Errorf("reseal = %d, %v", n, err)
	}
}
