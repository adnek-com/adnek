package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestGeoIPDownload(t *testing.T) {
	got := geoipURLs("https://x/db-{month}.gz", time.Date(2027, 1, 2, 0, 30, 0, 0, time.UTC))
	if want := []string{"https://x/db-2027-01.gz", "https://x/db-2026-12.gz"}; !slices.Equal(got, want) {
		t.Errorf("geoipURLs = %v, want %v", got, want)
	}
	if got := geoipURLs("https://x/fixed.mmdb", time.Now()); len(got) != 1 {
		t.Errorf("fixed URL: %v", got)
	}

	// This month 404, last month a gzip that is no MMDB: both tried, nothing installed, an error.
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if len(paths) == 1 {
			http.NotFound(w, r)
			return
		}
		zw := gzip.NewWriter(w)
		_, _ = zw.Write([]byte("not an mmdb"))
		_ = zw.Close()
	}))
	defer srv.Close()
	out := filepath.Join(t.TempDir(), "db.mmdb")
	args := []string{"download", "--out", out, "--url", srv.URL + "/db-{month}.mmdb.gz"}
	if err := geoipCmd(t.Context(), args, io.Discard, io.Discard); err == nil {
		t.Fatal("invalid database: want error")
	}
	if len(paths) != 2 {
		t.Errorf("requests = %v, want this and last month", paths)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("invalid database was installed")
	}

	// An old file survives a failed download; a fresh one is not downloaded again.
	if err := os.WriteFile(out, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-40 * 24 * time.Hour)
	_ = os.Chtimes(out, old, old)
	var stdout bytes.Buffer
	if err := geoipCmd(t.Context(), args, &stdout, io.Discard); err != nil || !strings.Contains(stdout.String(), "keeping the old file") {
		t.Errorf("old file: err %v, output %q", err, stdout.String())
	}
	_ = os.Chtimes(out, time.Now(), time.Now())
	paths = nil
	if err := geoipCmd(t.Context(), args, io.Discard, io.Discard); err != nil || len(paths) != 0 {
		t.Errorf("fresh file: err %v, requests %v", err, paths)
	}
}
