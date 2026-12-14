package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// TestDispatchKeyNotSettable: only api.Dispatch, in this process, skips authentication (MCP concept §4.2, risk 5).
// Nothing an HTTP request carries reaches the dispatch key, on the public router or on an internal one without an
// authenticator (the MCP write tools' router), and Dispatch reaches /api/v1 only.
func TestDispatchKeyNotSettable(t *testing.T) {
	for name, o := range map[string]Options{
		"public":   {Sites: testSites, Engine: &fakeEngine{}, Auth: auth.New(testVerifier{}, nil)},
		"internal": {Sites: testSites, Engine: &fakeEngine{}},
	} {
		mux := http.NewServeMux()
		Register(mux, o)
		srv := httptest.NewServer(mux)
		for _, h := range []map[string]string{
			{},
			{"X-Adnek-Dispatch": "1", "X-Dispatch": "1", "X-Principal": `{"Kind":1,"UserID":1}`},
			{"Cookie": "dispatchKey=1; adnek.principal=1"},
			{"Authorization": "Dispatch 1"},
		} {
			req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/sites", nil)
			for k, v := range h {
				req.Header.Set(k, v)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s router, headers %v: %d, want 401", name, h, resp.StatusCode)
			}
		}
		srv.Close()

		p := svcToken(1, authz.StatsRead)
		d, err := Dispatch(t.Context(), mux, p, iam.Client{}, http.MethodGet, "/api/v1/sites", nil)
		if err != nil || d.Status != http.StatusOK || !strings.Contains(string(d.Body), "Site A") || strings.Contains(string(d.Body), "Site B") {
			t.Errorf("%s router, dispatched: %d %s (%v)", name, d.Status, d.Body, err)
		}
		// The principal is checked as usual: no scope, no access.
		if d, _ := Dispatch(t.Context(), mux, svcToken(1, authz.IngestWrite), iam.Client{}, http.MethodGet, "/api/v1/sites/1", nil); d.OK() {
			t.Errorf("%s router: dispatched without the scope: %d", name, d.Status)
		}
		for _, path := range []string{"/mcp", "/api/openapi.json", "/"} {
			if d, _ := Dispatch(t.Context(), mux, p, iam.Client{}, http.MethodGet, path, nil); d.Status != http.StatusNotFound {
				t.Errorf("%s router: Dispatch %s = %d, want 404", name, path, d.Status)
			}
		}
	}
}
