package enrich

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/event"
)

func TestGeoIPURLs(t *testing.T) {
	urls, dates := GeoIPURLs("https://x/db-{month}.gz", time.Date(2027, 1, 2, 0, 30, 0, 0, time.UTC))
	if want := []string{"https://x/db-2027-01.gz", "https://x/db-2026-12.gz"}; !slices.Equal(urls, want) {
		t.Errorf("urls = %v, want %v", urls, want)
	}
	if !dates[1].Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("dates = %v", dates)
	}
	if urls, _ := GeoIPURLs("https://x/fixed.mmdb", time.Now()); len(urls) != 1 {
		t.Errorf("fixed URL: %v", urls)
	}
}

// tinyMMDB is a valid MaxMind DB (IPv4, one search tree node) that maps 0.0.0.0/1 to country DE.
func tinyMMDB() []byte {
	str := func(s string) []byte { return append([]byte{0x40 | byte(len(s))}, s...) }
	var b bytes.Buffer
	b.Write([]byte{0, 0, 17, 0, 0, 1}) // node 0: left -> data at offset 0 (1 node + 16), right -> no data
	b.Write(make([]byte, 16))          // data section separator
	b.WriteByte(0xE1)                  // {"country": {"iso_code": "DE"}}
	b.Write(str("country"))
	b.WriteByte(0xE1)
	b.Write(str("iso_code"))
	b.Write(str("DE"))
	b.WriteString("\xAB\xCD\xEFMaxMind.com")
	b.WriteByte(0xE6) // metadata map with 6 entries
	b.Write(str("binary_format_major_version"))
	b.Write([]byte{0xA1, 2})
	b.Write(str("binary_format_minor_version"))
	b.WriteByte(0xA0)
	b.Write(str("database_type"))
	b.Write(str("Test"))
	b.Write(str("ip_version"))
	b.Write([]byte{0xA1, 4})
	b.Write(str("node_count"))
	b.Write([]byte{0xC1, 1})
	b.Write(str("record_size"))
	b.Write([]byte{0xA1, 24})
	return b.Bytes()
}

// I-29: the worker starts without geo, downloads in the background, then enriches with it; a fresh file is not
// downloaded again.
func TestKeepGeoIP(t *testing.T) {
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(tinyMMDB())
	_ = zw.Close()
	var requests atomic.Int32
	month := time.Now().UTC().Format("2006-01")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if !strings.Contains(r.URL.Path, month) {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(gz.Bytes())
	}))
	defer srv.Close()

	e, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	raw := event.Raw{IP: "1.2.3.4", URL: "https://a.example/"}
	if c := e.Enrich(raw).Country; c != "" {
		t.Fatalf("country before the download = %q", c)
	}
	path := filepath.Join(t.TempDir(), "db.mmdb")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for range 2 { // the second run finds the fresh file and only loads it
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { e.KeepGeoIP(ctx, srv.URL+"/db-{month}.mmdb.gz", path, log); close(done) }()
		deadline := time.Now().Add(30 * time.Second) // a loaded CI or dev machine needs more than a few seconds
		for e.Enrich(raw).Country != "DE" {
			if time.Now().After(deadline) {
				t.Fatal("geo database not loaded")
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
		<-done
		_ = e.Close()
		e.geo = nil
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("requests = %d, want 1 (the second start reuses the fresh file)", n)
	}
	st, err := os.Stat(path)
	if err != nil || st.ModTime().UTC().Day() != 1 {
		t.Errorf("file dated %v (%v), want the first of the month", st.ModTime(), err)
	}
}

// ARCH-11/INJ-5: a license key in the download URL never reaches errors or logs, and https never redirects to http.
func TestGeoIPURLRedacted(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	out := filepath.Join(t.TempDir(), "db.mmdb")
	_, err := FetchGeoIP(t.Context(), srv.URL+"/db.mmdb?license_key=s3cret", out, time.Now())
	if err == nil || strings.Contains(err.Error(), "s3cret") || !strings.Contains(err.Error(), "/db.mmdb") {
		t.Errorf("error %v, want the URL without its query", err)
	}
	_, err = FetchGeoIP(t.Context(), "http://127.0.0.1:1/db.mmdb?license_key=s3cret", out, time.Now()) // connection refused
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("transport error %v leaks the key", err)
	}
	if got := redactURL("https://u:p@download.example/db?license_key=k#f"); got != "https://download.example/db" {
		t.Errorf("redactURL = %q", got)
	}
	tls := httptest.NewTLSServer(http.RedirectHandler("http://127.0.0.1:1/db", http.StatusFound))
	defer tls.Close()
	geoIPClient.Transport = tls.Client().Transport
	defer func() { geoIPClient.Transport = nil }()
	if _, err := FetchGeoIP(t.Context(), tls.URL+"/db", out, time.Now()); err == nil || !strings.Contains(err.Error(), "redirect leaves https") {
		t.Errorf("https to http redirect: %v", err)
	}
}
