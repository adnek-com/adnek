package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestImportLogs(t *testing.T) {
	var (
		mu     sync.Mutex
		chunks []string
		query  string
		fails  = 1 // the first request answers 503 once
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/api/v1/ingest/logs" || r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if fails > 0 {
			fails--
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"title":"Service unavailable","detail":"try again"}`)
			return
		}
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		b, _ := io.ReadAll(zr)
		chunks, query = append(chunks, string(b)), r.URL.RawQuery
		n := strings.Count(string(b), "\n") - strings.Count(string(b), "#")
		_, _ = io.WriteString(w, `{"lines":`+strconv.Itoa(n)+`,"pageviews":1,"bot_hits":0,"skipped":{"static":1}}`)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("ADNEK_URL", srv.URL)
	t.Setenv("ADNEK_TOKEN", "good")
	oldChunk, oldBackoff := importChunk, importBackoff
	importChunk, importBackoff = 150, time.Millisecond
	t.Cleanup(func() { importChunk, importBackoff = oldChunk, oldBackoff })

	log := "#Version: 1.0\n#Fields: date time c-ip cs-uri-stem\n" + strings.Repeat("2026-10-10\t13:55:36\t203.0.113.7\t/a-rather-long-path-for-chunking\n", 6)
	stdin = strings.NewReader(log)
	t.Cleanup(func() { stdin = nil })
	var out bytes.Buffer
	if err := run(t.Context(), []string{"import-logs", "--site", "3", "--format", "cloudfront", "--pageviews=false", "-"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(chunks) < 2 {
		t.Fatalf("chunks = %d", len(chunks))
	}
	for i, c := range chunks {
		if !strings.HasPrefix(c, "#Fields: date time c-ip cs-uri-stem\n") {
			t.Errorf("chunk %d does not start with the #Fields line: %q", i, c)
		}
	}
	if !strings.Contains(query, "site=3") || !strings.Contains(query, "pageviews=false") || !strings.Contains(query, "format=cloudfront") {
		t.Errorf("query = %s", query)
	}
	if got := out.String(); !strings.Contains(got, "lines: 6\n") || !strings.Contains(got, "skipped static: ") {
		t.Errorf("summary = %q", got)
	}

	if err := run(t.Context(), []string{"import-logs"}, &out, io.Discard); err == nil {
		t.Error("missing FILE accepted")
	}
}
