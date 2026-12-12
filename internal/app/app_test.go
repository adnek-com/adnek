package app

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/adnek-com/adnek/internal/config"
)

func TestNeedsFor(t *testing.T) {
	tests := []struct {
		roles []string
		want  needs
	}{
		{[]string{config.RoleAll}, needs{postgres: true, clickhouse: true, queue: true, query: true}},
		{[]string{config.RoleWeb}, needs{}},
		{[]string{config.RoleCollector}, needs{postgres: true, queue: true}},                // query false: no postgres readiness check
		{[]string{config.RoleWorker}, needs{postgres: true, clickhouse: true, queue: true}}, // retention job
		{[]string{config.RoleAPI}, needs{postgres: true, clickhouse: true, query: true}},
		{[]string{config.RoleMCP, config.RoleWeb}, needs{postgres: true, clickhouse: true, query: true}},
	}
	for _, tt := range tests {
		if got := needsFor(config.Config{Roles: tt.roles}); got != tt.want {
			t.Errorf("needsFor(%v) = %+v, want %+v", tt.roles, got, tt.want)
		}
	}
}

func TestTrackerHandler(t *testing.T) {
	rec := httptest.NewRecorder()
	trackerHandler(nil)(rec, httptest.NewRequest(http.MethodGet, "/adnek.js", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("not built: status %d, want 404", rec.Code)
	}

	rec = httptest.NewRecorder()
	trackerHandler([]byte("x()"))(rec, httptest.NewRequest(http.MethodGet, "/adnek.js", nil))
	h := rec.Header()
	if rec.Code != http.StatusOK || rec.Body.String() != "x()" ||
		h.Get("Content-Type") != "application/javascript; charset=utf-8" ||
		h.Get("Cache-Control") != "public, max-age=3600" ||
		h.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("built: status %d body %q headers %v", rec.Code, rec.Body, h)
	}
}
