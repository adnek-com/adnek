package adnek

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
)

func TestMiddlewareReportsPanicsWithTheRequest(t *testing.T) {
	var mu sync.Mutex
	var got [][]map[string]any
	replies := []int{http.StatusServiceUnavailable, http.StatusBadRequest, http.StatusAccepted}
	ingest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/api/v1/ingest/events" || r.Header.Get("Authorization") != "Bearer adks_test" {
			t.Errorf("got %s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var batch []map[string]any
		_ = json.NewDecoder(r.Body).Decode(&batch)
		got = append(got, batch)
		status := replies[0]
		replies = replies[1:]
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(status)
		if status == http.StatusBadRequest {
			_, _ = w.Write([]byte(`{"invalid":[{"index":1,"detail":"bad"}]}`))
		}
	}))
	defer ingest.Close()

	ad := New(ingest.URL, "adks_test", 7)
	ad.Release, ad.Env = "v1", "Production"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/{id}", func(http.ResponseWriter, *http.Request) { panic("nil map") })
	app := httptest.NewServer(ad.Middleware(mux))
	defer app.Close()
	// The manual capture first: the panic follows within milliseconds, so both share a batch (the client may wait
	// longer for the aborted connection than the 1 s flush tick).
	ad.Capture(nil, errors.New("job failed"), true, map[string]string{"job": "import"})
	req, _ := http.NewRequest(http.MethodGet, app.URL+"/users/42?token=secret", nil)
	req.Header.Set("User-Agent", "UA test")
	req.Header.Set("Cookie", "sid=1")
	if res, err := http.DefaultClient.Do(req); err == nil {
		_ = res.Body.Close() // the server aborts the connection after the re-panic
	}
	ad.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 3 || len(got[0]) != 2 || len(got[2]) != 1 {
		t.Fatalf("got batches %v, want 2 events, retried, then 1 after the 400", got)
	}
	ev := got[0][1]
	props := ev["props"].(map[string]any)
	host := strings.TrimPrefix(app.URL, "http://")
	for k, want := range map[string]any{
		"type": "exception", "name": "panic", "url": "http://" + host + "/users/42", "route": "/users/{id}",
		"ip": "127.0.0.1", "ua": "UA test", "release": "v1", "env": "production", "site": float64(7),
	} {
		if ev[k] != want {
			t.Errorf("%s = %v, want %v", k, ev[k], want)
		}
	}
	if props["message"] != "nil map" || props["fatal"] != "1" {
		t.Errorf("props = %v", props)
	}
	if !strings.Contains(ev["stack"].(string), "panic") || strings.Contains(ev["url"].(string), "secret") {
		t.Errorf("stack or url wrong: %v", ev)
	}
	if b, _ := json.Marshal(ev); strings.Contains(string(b), "sid=1") {
		t.Error("cookie sent")
	}
	if p := got[2][0]["props"].(map[string]any); p["message"] != "job failed" || p["fatal"] != "0" || p["job"] != "import" {
		t.Errorf("manual capture = %v", got[2][0])
	}
}

// ingest plays the endpoint: it answers with statuses in order (then 202) and records each batch.
func ingest(t *testing.T, statuses ...int) (*httptest.Server, func() [][]map[string]any) {
	var mu sync.Mutex
	var got [][]map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var batch []map[string]any
		_ = json.NewDecoder(r.Body).Decode(&batch)
		got = append(got, batch)
		status := http.StatusAccepted
		if len(statuses) > 0 {
			status, statuses = statuses[0], statuses[1:]
		}
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, func() [][]map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return got
	}
}

func messages(batches [][]map[string]any) [][]string {
	out := [][]string{}
	for _, b := range batches {
		var m []string
		for _, ev := range b {
			m = append(m, ev["props"].(map[string]any)["message"].(string))
		}
		out = append(out, m)
	}
	return out
}

func TestTooLargeSplitsTheBatch(t *testing.T) {
	srv, got := ingest(t, http.StatusRequestEntityTooLarge, http.StatusRequestEntityTooLarge)
	ad := New(srv.URL, "adks_test", 7)
	for _, m := range []string{"a", "b", "c"} {
		ad.Capture(nil, errors.New(m), true, nil)
	}
	ad.Close()
	// 413 for all three, 413 for "a" alone (dropped), then "b" and "c" accepted.
	if m := fmt.Sprint(messages(got())); m != "[[a b c] [a] [b c]]" {
		t.Errorf("sent %s", m)
	}
}

func TestTrustProxyTakesTheEntryTheProxyAppended(t *testing.T) {
	srv, got := ingest(t)
	ad := New(srv.URL, "adks_test", 7)
	ad.TrustProxy = true
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Forwarded-For", "203.0.113.66, 198.51.100.1") // a forged entry, then the one the proxy saw
	ad.Capture(r, errors.New("one proxy"), true, nil)
	ad.ProxyHops = 2
	r.Header.Set("X-Forwarded-For", "203.0.113.66, 198.51.100.7")
	r.Header.Add("X-Forwarded-For", "10.0.0.1")
	ad.Capture(r, errors.New("two proxies"), true, nil)
	ad.Close()
	b := got()
	if len(b) != 1 || len(b[0]) != 2 || b[0][0]["ip"] != "198.51.100.1" || b[0][1]["ip"] != "198.51.100.7" {
		t.Errorf("sent %v", b)
	}
}

func TestRetriesKeepTheEventIDs(t *testing.T) {
	srv, got := ingest(t, http.StatusServiceUnavailable)
	ad := New(srv.URL, "adks_test", 7)
	ad.Capture(nil, errors.New("a"), true, nil)
	ad.Capture(nil, errors.New("b"), true, nil)
	ad.Close()
	var eids [][]any
	for _, b := range got() {
		var ids []any
		for _, ev := range b {
			ids = append(ids, ev["eid"])
		}
		eids = append(eids, ids)
	}
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	if len(eids) != 2 || len(eids[0]) != 2 || eids[0][0] == eids[0][1] || fmt.Sprint(eids[0]) != fmt.Sprint(eids[1]) ||
		!uuid.MatchString(fmt.Sprint(eids[0][0])) {
		t.Errorf("event ids %v, want two UUIDs, the same in the retry", eids)
	}
}
