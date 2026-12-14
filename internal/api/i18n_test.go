package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"
)

// TestErrorLocalization: problem texts follow Accept-Language; type, status and location stay English.
func TestErrorLocalization(t *testing.T) {
	api := newTestAPI(t, &fakeEngine{})
	de := "Accept-Language: de-DE,de;q=0.9,en;q=0.5"
	decode := func(t *testing.T, body []byte) huma.ErrorModel {
		t.Helper()
		var m huma.ErrorModel
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	// Middleware error (unauthenticated).
	resp := api.Get("/api/v1/me", de)
	m := decode(t, resp.Body.Bytes())
	if resp.Code != http.StatusUnauthorized || m.Type != "unauthorized" || m.Title != "Nicht angemeldet" || m.Detail != "Anmeldedaten fehlen oder sind ungültig" {
		t.Errorf("401 = %d %+v", resp.Code, m)
	}

	// Handler error with a formatted text: not found.
	resp = api.Get("/api/v1/sites/99", bearer("org1"), de)
	if m := decode(t, resp.Body.Bytes()); resp.Code != http.StatusNotFound || m.Detail != "Website nicht gefunden" || m.Title != "Nicht gefunden" {
		t.Errorf("404 = %d %+v", resp.Code, m)
	}

	// Request validation: per-field messages translated, locations untouched; the detail names the reasons (I-20).
	body := map[string]any{"site_ids": []uint32{1}, "from": "2026-01-01", "to": "2026-01-31"}
	resp = api.Post("/api/v1/query", bearer("org1"), de, body)
	m = decode(t, resp.Body.Bytes())
	if resp.Code != http.StatusUnprocessableEntity || m.Detail != "Validierung fehlgeschlagen: body: Pflichtfeld metrics fehlt" || len(m.Errors) == 0 ||
		m.Errors[0].Message != "Pflichtfeld metrics fehlt" || m.Errors[0].Location != "body" {
		t.Errorf("422 = %d %s", resp.Code, resp.Body)
	}

	// Authz denial: the reason code stays, the detail is German.
	resp = api.Post("/api/v1/query", bearer("ingest"), de, map[string]any{"site_ids": []uint32{1}, "from": "2026-01-01", "to": "2026-01-31", "metrics": []string{"visits"}})
	if m := decode(t, resp.Body.Bytes()); resp.Code != http.StatusForbidden || m.Type != "insufficient_scope" || m.Detail != "Dem Token fehlt der Scope stats:read" {
		t.Errorf("403 = %d %+v", resp.Code, m)
	}

	resp = api.Post("/api/v1/query", bearer("org1"), body)
	if m := decode(t, resp.Body.Bytes()); m.Detail != "validation failed: body: expected required property metrics to be present" {
		t.Errorf("English 422 detail %q", m.Detail)
	}

	// English without the header (a token has no account language).
	resp = api.Get("/api/v1/sites/99", bearer("org1"))
	if m := decode(t, resp.Body.Bytes()); m.Detail != "site not found" || m.Title != "Not Found" {
		t.Errorf("English 404 %+v", m)
	}
}
