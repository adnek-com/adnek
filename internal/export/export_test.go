package export

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestNormalize(t *testing.T) {
	s := &Service{}
	in, err := s.Normalize(Input{Endpoint: " https://s3.example.com/ ", Bucket: "my-bucket", Prefix: "/adnek/raw/", AccessKeyID: "AK"})
	if err != nil || in.Endpoint != "https://s3.example.com" || in.Prefix != "adnek/raw" || in.Region != "us-east-1" {
		t.Fatalf("normalize = %+v, %v", in, err)
	}
	ok := Input{Endpoint: "https://s3.example.com", Bucket: "bkt", AccessKeyID: "AK"}
	for name, mut := range map[string]func(*Input){
		"http without private endpoints": func(i *Input) { i.Endpoint = "http://minio:9000" },
		"path in endpoint":               func(i *Input) { i.Endpoint = "https://s3.example.com/bkt" },
		"credentials in endpoint":        func(i *Input) { i.Endpoint = "https://u:p@s3.example.com" },
		"no host":                        func(i *Input) { i.Endpoint = "s3.example.com" },
		"upper-case bucket":              func(i *Input) { i.Bucket = "Bucket" },
		"short bucket":                   func(i *Input) { i.Bucket = "ab" },
		"bad region":                     func(i *Input) { i.Region = "EU Central" },
		"bad prefix":                     func(i *Input) { i.Prefix = "a b" },
		"double slash prefix":            func(i *Input) { i.Prefix = "a//b" },
		"no access key":                  func(i *Input) { i.AccessKeyID = " " },
	} {
		in := ok
		mut(&in)
		var ie *InvalidError
		if _, err := s.Normalize(in); !errors.As(err, &ie) {
			t.Errorf("%s: err = %v, want InvalidError", name, err)
		}
	}
	in = ok
	in.Endpoint = "http://minio:9000"
	if _, err := (&Service{AllowPrivate: true}).Normalize(in); err != nil {
		t.Errorf("http with private endpoints: %v", err)
	}
	// Only listed hosts may be private: an org admin cannot point the export at another internal service.
	listed := &Service{PrivateHosts: []string{"minio:9000"}}
	if _, err := listed.Normalize(in); err != nil {
		t.Errorf("http to a listed host: %v", err)
	}
	in.Endpoint = "http://vault:8200"
	if _, err := listed.Normalize(in); err == nil {
		t.Error("http to an unlisted host accepted")
	}
	if listed.Private("https://vault:8200") || !listed.Private("https://MINIO:9000") || !(&Service{PrivateHosts: []string{"minio"}}).Private("http://minio:9000") {
		t.Error("Private picks the wrong hosts")
	}
}

func TestDueDays(t *testing.T) {
	day := func(s string) time.Time { d, _ := time.Parse(time.DateOnly, s); return d }
	at := func(s string) time.Time { d, _ := time.Parse(time.RFC3339, s); return d }
	join := func(ds []time.Time) string {
		var out []string
		for _, d := range ds {
			out = append(out, d.Format(time.DateOnly))
		}
		return strings.Join(out, ",")
	}
	for _, c := range []struct{ now, created, want string }{
		{"2026-12-13T01:59:00Z", "2026-12-13T00:30:00Z", ""},           // yesterday is not ready yet
		{"2026-12-13T02:00:00Z", "2026-12-13T00:30:00Z", "2026-12-12"}, // ready: the day before creation
		{"2026-12-13T10:00:00Z", "2026-12-01T00:00:00Z", "2026-12-06,2026-12-07,2026-12-08,2026-12-09,2026-12-10,2026-12-11,2026-12-12"},
	} {
		if got := join(DueDays(at(c.now), at(c.created))); got != c.want {
			t.Errorf("DueDays(%s, %s) = %s, want %s", c.now, c.created, got, c.want)
		}
	}
	if k := ObjectKey("raw", 7, day("2026-12-12"), "events"); k != "raw/site=7/date=2026-12-12/events.ndjson.gz" {
		t.Errorf("key = %s", k)
	}
	if k := ObjectKey("", 7, day("2026-12-12"), "visits"); k != "site=7/date=2026-12-12/visits.ndjson.gz" {
		t.Errorf("key without prefix = %s", k)
	}
}

// fakeStore is an in-memory Store.
type fakeStore struct {
	mu    sync.Mutex
	dest  *Destination
	sites []sites.Site
	runs  map[string]Run
}

func (f *fakeStore) TryAdvisoryLock(context.Context, int64) (func(), bool, error) {
	return func() {}, true, nil
}
func (f *fakeStore) ExportDestination(context.Context, uint32) (Destination, error) {
	if f.dest == nil {
		return Destination{}, ErrNotConfigured
	}
	return *f.dest, nil
}
func (f *fakeStore) SaveExportDestination(_ context.Context, d Destination) (Destination, error) {
	if len(d.SecretSealed) == 0 {
		d.SecretSealed = f.dest.SecretSealed
	}
	d.CreatedAt = time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	f.dest = &d
	return d, nil
}
func (f *fakeStore) DeleteExportDestination(context.Context, uint32) error { f.dest = nil; return nil }
func (f *fakeStore) ExportDestinations(context.Context) ([]Destination, error) {
	return []Destination{*f.dest}, nil
}
func (f *fakeStore) ExportRuns(context.Context, uint32, time.Time) ([]Run, error) {
	var out []Run
	for _, r := range f.runs {
		out = append(out, r)
	}
	return out, nil
}
func (f *fakeStore) SaveExportRun(_ context.Context, r Run) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := r.Day.Format(time.DateOnly) + "/" + string(rune('0'+r.SiteID))
	r.Attempts = f.runs[k].Attempts + 1
	f.runs[k] = r
	return nil
}
func (f *fakeStore) PruneExportRuns(context.Context, time.Time) error { return nil }
func (f *fakeStore) ListSitesByOrg(context.Context, uint32) ([]sites.Site, error) {
	return f.sites, nil
}

type plainSealer struct{}

func (plainSealer) Seal(p []byte, _ string) ([]byte, error) {
	return append([]byte("sealed:"), p...), nil
}
func (plainSealer) Open(s []byte, _ string) ([]byte, error) {
	return bytes.TrimPrefix(s, []byte("sealed:")), nil
}

// fakeSource has 3 events (pages of 2) and one visit per site and day.
type fakeSource struct{ visitorIDs []bool }

func (f *fakeSource) RawEvents(_ context.Context, _, siteID uint32, q semantic.RawEventsQuery) (*semantic.RawEventPage, error) {
	f.visitorIDs = append(f.visitorIDs, q.VisitorIDs)
	vid := "00000000000000aa"
	all := []semantic.RawEvent{{ID: "a", SiteID: siteID}, {ID: "b", SiteID: siteID}, {ID: "c", SiteID: siteID, VisitorID: &vid}}
	if q.Cursor == "" {
		return &semantic.RawEventPage{Events: all[:2], NextCursor: "next"}, nil
	}
	return &semantic.RawEventPage{Events: all[2:]}, nil
}

func (f *fakeSource) EachRawVisit(_ context.Context, _, siteID uint32, _ string, _ bool, fn func(semantic.RawVisit) error) (int, error) {
	return 1, fn(semantic.RawVisit{ID: "v", SiteID: siteID})
}

// The job writes both files per website or app and due day (groups skipped), records the runs, and skips done days on
// the next check; visitor ids follow the destination and the site's visitor log.
func TestJobRunOnce(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		b, _ := io.ReadAll(r.Body)
		objects[r.URL.Path] = b
	}))
	defer srv.Close()
	store := &fakeStore{runs: map[string]Run{}, sites: []sites.Site{
		{ID: 1, OrgID: 9, Kind: sites.KindWebsite, VisitorLogEnabled: true},
		{ID: 2, OrgID: 9, Kind: sites.KindApp},
		{ID: 3, OrgID: 9, Kind: sites.KindGroup},
	}}
	svc := &Service{Store: store, Sealer: plainSealer{}}
	store.dest = &Destination{SecretSealed: []byte("x")}
	if _, err := svc.Save(t.Context(), 9, Input{Enabled: true, Endpoint: "https://s3.example.com", Bucket: "bkt", Prefix: "p",
		AccessKeyID: "AK", Secret: "SK", VisitorIDs: true}); err != nil {
		t.Fatal(err)
	}
	store.dest.Endpoint = srv.URL // the test server is http on loopback
	src := &fakeSource{}
	j := &Job{Svc: svc, Data: src, HTTP: srv.Client(), Now: func() time.Time { return time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC) }}
	if ran, err := j.RunOnce(t.Context()); !ran || err != nil {
		t.Fatalf("run = %v, %v", ran, err)
	}
	if len(objects) != 4 || len(store.runs) != 2 {
		t.Fatalf("objects %v, runs %v", keys(objects), store.runs)
	}
	ev := gunzip(t, objects["/bkt/p/site=1/date=2026-12-12/events.ndjson.gz"])
	if lines := strings.Split(strings.TrimSpace(ev), "\n"); len(lines) != 3 || !strings.Contains(lines[2], `"visitor_id":"00000000000000aa"`) {
		t.Errorf("events file = %s", ev)
	}
	if v := gunzip(t, objects["/bkt/p/site=2/date=2026-12-12/visits.ndjson.gz"]); !strings.Contains(v, `"id":"v","site_id":2`) {
		t.Errorf("visits file = %s", v)
	}
	if want := []bool{true, true, false, false}; len(src.visitorIDs) != 4 || src.visitorIDs[0] != want[0] || src.visitorIDs[2] != want[2] {
		t.Errorf("visitor ids asked = %v, want site 1 with, site 2 (visitor log off) without", src.visitorIDs)
	}
	for _, r := range store.runs {
		if !r.OK || r.Events != 3 || r.Visits != 1 {
			t.Errorf("run = %+v", r)
		}
	}
	// Next hour: nothing new is due, nothing is uploaded again.
	objects = map[string][]byte{}
	j.Now = func() time.Time { return time.Date(2026, 12, 13, 4, 0, 0, 0, time.UTC) }
	if _, err := j.RunOnce(t.Context()); err != nil || len(objects) != 0 {
		t.Errorf("second run uploaded %v, %v", keys(objects), err)
	}
	// Next day with a refused upload: the run is recorded as failed and the destination's turn ends.
	fail = true
	j.Now = func() time.Time { return time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC) }
	if _, err := j.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	failed := 0
	for _, r := range store.runs {
		if !r.OK {
			failed++
			if r.Error != "upload events: bucket answered 403" {
				t.Errorf("failed run error = %q", r.Error)
			}
		}
	}
	if failed != 1 {
		t.Errorf("failed runs = %d, want 1 (the turn ends at the first failure): %v", failed, store.runs)
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func gunzip(t *testing.T, b []byte) string {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	out, _ := io.ReadAll(r)
	var probe map[string]any
	if line, _, _ := strings.Cut(string(out), "\n"); json.Unmarshal([]byte(line), &probe) != nil {
		t.Errorf("not NDJSON: %s", out)
	}
	return string(out)
}
