package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeAPI answers the client endpoints like the real API (shapes from internal/api) and records request bodies.
func fakeAPI(t *testing.T, bodies map[string]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer good" {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"title":"Unauthorized","status":401,"detail":"invalid token"}`)
				return
			}
			b, _ := io.ReadAll(r.Body)
			bodies[r.Method+" "+r.URL.RequestURI()] = string(b)
			h(w, r)
		}
	}
	mux.HandleFunc("GET /api/v1/sites", auth(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"sites":[{"id":1,"org_id":1,"name":"Shop","domain":"shop.example","timezone":"Europe/Berlin","last_event_at":null,"kind":"website","features":[]}]}`)
	}))
	mux.HandleFunc("POST /api/v1/query", auth(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"columns":[{"id":"page","kind":"dimension","type":"string"},{"id":"visitors","kind":"metric","type":"number"},{"id":"bounce_rate","kind":"metric","type":"number"}],
			"rows":[["/a, b",12,0.125],["/c",3,null]]}`)
	}))
	mux.HandleFunc("POST /api/v1/query/export", auth(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-adnek-Truncated", "true")
		_, _ = io.WriteString(w, "PK-fake-xlsx")
	}))
	mux.HandleFunc("GET /api/v1/sites/{id}/goals", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") != "1" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"title":"Not Found","status":404,"detail":"site not found"}`)
			return
		}
		_, _ = io.WriteString(w, `{"goals":[{"id":7,"site_id":1,"name":"Signup","match_type":"path_equals","match_value":"/welcome","value":9.9,"archived":false}]}`)
	}))
	mux.HandleFunc("POST /api/v1/sites/{id}/goals", auth(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":8,"site_id":1,"name":"Buy","match_type":"event_name","match_value":"buy","value":null}`)
	}))
	mux.HandleFunc("POST /api/v1/annotations", auth(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":42,"site_id":1,"day":"2026-12-11","note":"Deploy","visibility":"org"}`)
	}))
	mux.HandleFunc("GET /api/v1/sites/{id}/realtime", auth(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"visitors_now":5,"visits_now":6,"minutes":[{"pageviews":2},{"pageviews":3}],
			"top_pages":[{"value":"/","visitors":4}],"top_channels":[{"value":"","visitors":5}],"top_countries":[],"feed":[]}`)
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func cliRun(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := run(context.Background(), args, &out, &errOut)
	return out.String() + errOut.String(), err
}

func exitCode(err error) int {
	var ec interface{ ExitCode() int }
	if errors.As(err, &ec) {
		return ec.ExitCode()
	}
	return -1
}

func TestClientCommands(t *testing.T) {
	bodies := map[string]string{}
	srv := fakeAPI(t, bodies)
	cfgFile := filepath.Join(t.TempDir(), "adnek", "cli.json")
	old := clientConfigPath
	clientConfigPath = func() (string, error) { return cfgFile, nil }
	t.Cleanup(func() { clientConfigPath = old })
	t.Setenv("ADNEK_URL", "")
	t.Setenv("ADNEK_TOKEN", "")

	// Not logged in: exit code 3 before any request.
	if _, err := cliRun(t, "sites", "list"); exitCode(err) != 3 {
		t.Fatalf("sites list without login: %v", err)
	}

	// login: a rejected token is not saved.
	stdin = strings.NewReader("bad\n")
	if _, err := cliRun(t, "login", "--url", srv.URL); exitCode(err) != 3 || !strings.Contains(err.Error(), "invalid token") {
		t.Fatalf("login with bad token: %v", err)
	}
	if _, err := os.Stat(cfgFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("config written for a rejected token: %v", err)
	}
	stdin = strings.NewReader("good\n")
	t.Cleanup(func() { stdin = os.Stdin })
	if out, err := cliRun(t, "login", "--url", srv.URL+"/"); err != nil || !strings.Contains(out, "1 sites readable") {
		t.Fatalf("login: %q %v", out, err)
	}
	st, err := os.Stat(cfgFile)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("config mode %v, want 0600", st.Mode().Perm())
	}

	out, err := cliRun(t, "sites", "list")
	if err != nil || !strings.Contains(out, "shop.example") || !strings.Contains(out, "KIND") || !strings.HasPrefix(out, "ID") {
		t.Fatalf("sites list: %q %v", out, err)
	}

	out, err = cliRun(t, "query", "--site", "1", "--metrics", "visitors,bounce_rate", "--dimensions", "page",
		"--from", "2026-11-01", "--to", "2026-11-30", "--filter", "country in DE,AT", "--format", "csv")
	if err != nil {
		t.Fatal(err)
	}
	if want := "page,visitors,bounce_rate\n\"/a, b\",12,0.125\n/c,3,\n"; out != want {
		t.Fatalf("query csv = %q, want %q", out, want)
	}
	var q map[string]any
	if err := json.Unmarshal([]byte(bodies["POST /api/v1/query"]), &q); err != nil {
		t.Fatal(err)
	}
	if q["from"] != "2026-11-01" || q["to"] != "2026-11-30" || len(q["filters"].([]any)) != 1 {
		t.Fatalf("query body: %v", q)
	}
	f := q["filters"].([]any)[0].(map[string]any)
	if f["dimension"] != "country" || f["op"] != "in" || len(f["values"].([]any)) != 2 {
		t.Fatalf("filter: %v", f)
	}

	// Default range: 30 days ending today.
	if _, err := cliRun(t, "query", "--site", "1", "--metrics", "visitors", "--format", "json"); err != nil {
		t.Fatal(err)
	}

	file := filepath.Join(t.TempDir(), "r.xlsx")
	out, err = cliRun(t, "export", "--site", "1", "--metrics", "visitors", "--format", "xlsx", "-o", file)
	if b, _ := os.ReadFile(file); err != nil || string(b) != "PK-fake-xlsx" || !strings.Contains(out, "10,000 rows") {
		t.Fatalf("export: %q %v", out, err)
	}
	if _, ok := bodies["POST /api/v1/query/export?format=xlsx"]; !ok {
		t.Fatalf("export request missing: %v", bodies)
	}

	if out, err = cliRun(t, "goals", "list", "--site", "1"); err != nil || !strings.Contains(out, "/welcome") || !strings.Contains(out, "9.9") {
		t.Fatalf("goals list: %q %v", out, err)
	}
	if _, err = cliRun(t, "goals", "list", "--site", "2"); exitCode(err) != 4 {
		t.Fatalf("goals list unknown site: %v", err)
	}
	if out, err = cliRun(t, "goals", "create", "--site", "1", "--name", "Buy", "--match", "event_name", "--value", "buy", "--revenue", "5"); err != nil || out != "8\n" {
		t.Fatalf("goals create: %q %v", out, err)
	}
	if !strings.Contains(bodies["POST /api/v1/sites/1/goals"], `"value":5`) {
		t.Fatalf("goal body: %s", bodies["POST /api/v1/sites/1/goals"])
	}

	if out, err = cliRun(t, "annotate", "--site", "1", "--note", "Deploy v1.2", "--day", "2026-12-11"); err != nil || out != "42\n" {
		t.Fatalf("annotate: %q %v", out, err)
	}
	if b := bodies["POST /api/v1/annotations"]; !strings.Contains(b, `"visibility":"org"`) || !strings.Contains(b, `"site_id":1`) {
		t.Fatalf("annotation body: %s", b)
	}

	if out, err = cliRun(t, "realtime", "--site", "1"); err != nil || !strings.Contains(out, "visitors (5 min): 5") ||
		!strings.Contains(out, "pageviews (30 min): 5") || !strings.Contains(out, "(direct)") {
		t.Fatalf("realtime: %q %v", out, err)
	}

	// Environment overrides the saved login.
	t.Setenv("ADNEK_TOKEN", "bad")
	if _, err := cliRun(t, "sites", "list"); exitCode(err) != 3 {
		t.Fatalf("env token not used: %v", err)
	}
	t.Setenv("ADNEK_TOKEN", "")

	if _, err := cliRun(t, "logout"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfgFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("logout kept the config")
	}
}

func TestClientUsage(t *testing.T) {
	t.Setenv("ADNEK_URL", "http://127.0.0.1:1")
	t.Setenv("ADNEK_TOKEN", "x")
	for _, args := range [][]string{
		{"sites"},
		{"sites", "list", "--format", "xml"},
		{"query", "--metrics", "visitors"},
		{"query", "--site", "1"},
		{"query", "--site", "1", "--metrics", "visitors", "--to", "11/30/2026"},
		{"query", "--site", "1", "--metrics", "visitors", "--filter", "country"},
		{"export", "--site", "1", "--metrics", "visitors", "--format", "pdf"},
		{"goals", "delete"},
		{"goals", "list"},
		{"goals", "create", "--site", "1", "--name", "x"},
		{"goals", "create", "--site", "1", "--name", "x", "--match", "manual", "--revenue", "-1"},
		{"annotate", "--site", "1"},
		{"realtime"},
		{"login"},
		{"login", "--url", "ftp://x"},
	} {
		if _, err := cliRun(t, args...); !errors.Is(err, errUsage) {
			t.Errorf("%q: %v, want usage error", args, err)
		}
	}
	if _, err := cliRun(t, "query", "-h"); !errors.Is(err, errHelpShown) {
		t.Errorf("query -h: %v", err)
	}
}
