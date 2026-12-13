package adnek

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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
			_, _ = w.Write([]byte(`{"invalid":[{"index":0,"detail":"bad"}]}`))
		}
	}))
	defer ingest.Close()

	ad := New(ingest.URL, "adks_test", 7)
	ad.Release, ad.Env = "v1", "Production"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/{id}", func(http.ResponseWriter, *http.Request) { panic("nil map") })
	app := httptest.NewServer(ad.Middleware(mux))
	defer app.Close()
	req, _ := http.NewRequest(http.MethodGet, app.URL+"/users/42?token=secret", nil)
	req.Header.Set("User-Agent", "UA test")
	req.Header.Set("Cookie", "sid=1")
	if res, err := http.DefaultClient.Do(req); err == nil {
		_ = res.Body.Close() // the server aborts the connection after the re-panic
	}
	ad.Capture(nil, errors.New("job failed"), true, map[string]string{"job": "import"})
	ad.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 3 || len(got[0]) != 2 || len(got[2]) != 1 {
		t.Fatalf("got batches %v, want 2 events, retried, then 1 after the 400", got)
	}
	ev := got[0][0]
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
