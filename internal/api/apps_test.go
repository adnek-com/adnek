package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestGetException(t *testing.T) {
	var got struct {
		org, site uint32
		fp        string
	}
	var fail error
	fn := func(_ context.Context, orgID, siteID uint32, fp string) (*semantic.ExceptionGroup, error) {
		got.org, got.site, got.fp = orgID, siteID, fp
		if fail != nil {
			return nil, fail
		}
		at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		return &semantic.ExceptionGroup{Fingerprint: fp, Type: "StateError", Message: "Bad state", Fatal: true,
			Stack: "#0 main (package:app/main.dart)", AppVersion: "1.2.0", FirstSeen: at, LastSeen: at.Add(time.Hour)}, nil
	}
	const path = "/api/v1/sites/%d/exceptions/0123456789abcdef"
	resp := newTestAPIWith(t, Options{Exception: fn}).Get(fmt.Sprintf(path, 3), bearer("org1"))
	body := resp.Body.String()
	if resp.Code != http.StatusOK || !strings.Contains(body, `"type":"StateError"`) || !strings.Contains(body, `"fatal":true`) ||
		!strings.Contains(body, `"app_version":"1.2.0"`) || !strings.Contains(body, `"last_seen":"2026-12-01T11:00:00Z"`) {
		t.Fatalf("status = %d: %s", resp.Code, body)
	}
	if got.org != 1 || got.site != 3 || got.fp != "0123456789abcdef" {
		t.Errorf("engine got %+v", got)
	}
	for name, tc := range map[string]struct {
		o    Options
		site uint32
		tok  string
		err  error
		want int
	}{
		"foreign site":  {Options{Exception: fn}, 2, "org1", nil, http.StatusNotFound},
		"missing scope": {Options{Exception: fn}, 1, "ingest", nil, http.StatusForbidden},
		"unknown group": {Options{Exception: fn}, 1, "org1", semantic.ErrExceptionNotFound, http.StatusNotFound},
		"busy":          {Options{Exception: fn}, 1, "org1", querylimit.ErrBusy, http.StatusTooManyRequests},
		"failure":       {Options{Exception: fn}, 1, "org1", fmt.Errorf("clickhouse down"), http.StatusInternalServerError},
		"unavailable":   {Options{}, 1, "org1", nil, http.StatusServiceUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			fail = tc.err
			resp := newTestAPIWith(t, tc.o).Get(fmt.Sprintf(path, tc.site), bearer(tc.tok))
			if resp.Code != tc.want || strings.Contains(resp.Body.String(), "clickhouse down") {
				t.Errorf("status = %d, want %d: %s", resp.Code, tc.want, resp.Body)
			}
		})
	}
}

func TestAppSiteSnippet(t *testing.T) {
	api, _, _, _ := newSitesAPI(t)
	resp := api.Post("/api/v1/sites", bearer("admin1"), map[string]any{"name": "Shop app", "domain": "com.example.my_app",
		"timezone": "UTC", "currency": "EUR", "kind": "app"})
	var got struct {
		ID          uint32   `json:"id"`
		Domain      string   `json:"domain"`
		Kind        string   `json:"kind"`
		Features    []string `json:"features"`
		Snippet     string   `json:"snippet"`
		SnippetKind string   `json:"snippet_kind"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil || resp.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", resp.Code, resp.Body)
	}
	want := fmt.Sprintf("await Adnek.init(const AdnekConfig(endpoint: 'https://stats.example', siteId: %d));\nAdnek.captureErrors();\n", got.ID)
	if got.Domain != "com.example.my_app" || got.SnippetKind != sites.SnippetFlutter || !strings.HasSuffix(got.Snippet, want) ||
		!strings.Contains(got.Snippet, "url: https://github.com/adnek-com/adnek-flutter.git\n      ref: v0.1.1") || got.Kind != sites.KindApp || !slices.Contains(got.Features, "app") {
		t.Errorf("app site = %+v", got)
	}
	website := sites.Site{ID: 3}
	if s, kind := sites.Snippet("https://stats.example/", website, nil, nil), sites.SnippetKind(website); kind != sites.SnippetHTML || !strings.HasPrefix(s, "<script defer src=\"https://stats.example/adnek.js\"") {
		t.Errorf("website snippet = %q %q", s, kind)
	}
}
