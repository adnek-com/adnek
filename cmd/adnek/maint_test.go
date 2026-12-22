package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// With embedded NATS (no ADNEK_NATS_URL) `adnek dead-letters` lists and purges through the server's internal port
// (ARCH-3).
func TestDeadLettersEmbedded(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodDelete {
			_, _ = io.WriteString(w, `{"purged":2}`)
			return
		}
		_, _ = io.WriteString(w, `[{"Seq":7,"Time":"2026-12-22T10:00:00Z","Subject":"adnek.dead.1","Error":"insert rejected","Replays":3}]`)
	}))
	defer srv.Close()
	t.Setenv("ADNEK_NATS_URL", "")
	t.Setenv("ADNEK_METRICS_ADDR", strings.TrimPrefix(srv.URL, "http://"))
	t.Setenv("ADNEK_POSTGRES_URL", "postgres://x@localhost/x")
	t.Setenv("ADNEK_CLICKHOUSE_URL", "clickhouse://x@localhost/x")
	var out bytes.Buffer
	if err := deadLetters(t.Context(), []string{"--show"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "7\t2026-12-22T10:00:00Z\tadnek.dead.1\treplays=3\tinsert rejected") || !strings.Contains(s, "1 dead letter(s)") {
		t.Errorf("--show printed %q", s)
	}
	out.Reset()
	if err := deadLetters(t.Context(), []string{"--purge"}, &out, io.Discard); err != nil || out.String() != "purged 2 dead letter(s)\n" {
		t.Errorf("--purge: %q, %v", out.String(), err)
	}
	if err := deadLetters(t.Context(), []string{"--replay"}, io.Discard, io.Discard); err == nil {
		t.Error("--replay with embedded NATS succeeded, want the restart hint")
	}
	if strings.Join(methods, ",") != "GET /internal/dead-letters,DELETE /internal/dead-letters" {
		t.Errorf("requests %v", methods)
	}
}
