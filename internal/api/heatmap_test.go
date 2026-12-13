package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/adnek-com/adnek/internal/semantic"
)

func TestGetHeatmap(t *testing.T) {
	var got semantic.HeatmapQuery
	page := ""
	fn := func(_ context.Context, orgID, siteID uint32, q semantic.HeatmapQuery) (*semantic.Heatmap, error) {
		got = q
		return &semantic.Heatmap{URL: page, Device: "desktop", Type: "click", Pages: []semantic.HeatmapPage{},
			Elements: []semantic.HeatmapElement{}, Scroll: []semantic.HeatmapReach{}, Points: []semantic.HeatmapPoint{}}, nil
	}
	api := newTestAPIWith(t, Options{Heatmap: fn})
	body := map[string]any{"from": "2026-03-01", "to": "2026-03-31"}
	// The frame origin only for the site's own hosts: an arbitrary page never gets the heatmap.
	for url, want := range map[string]string{
		"https://www.c.example/pricing": "https://www.c.example",
		"http://c.example/":             "http://c.example",
		"https://evil.example/":         "",
		"javascript:alert(1)":           "",
	} {
		page = url
		resp := api.Post("/api/v1/sites/3/heatmap", bearer("org1"), body)
		var out semantic.Heatmap
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &out) != nil || out.FrameOrigin != want {
			t.Errorf("%s: status %d frame_origin %q, want %q", url, resp.Code, out.FrameOrigin, want)
		}
	}
	if got.Timezone != "Europe/Berlin" {
		t.Errorf("timezone %q, want the site's", got.Timezone)
	}
	if resp := api.Post("/api/v1/sites/2/heatmap", bearer("org1"), body); resp.Code != http.StatusNotFound {
		t.Errorf("foreign site: %d", resp.Code)
	}
	if resp := newTestAPIWith(t, Options{}).Post("/api/v1/sites/3/heatmap", bearer("org1"), body); resp.Code != http.StatusServiceUnavailable {
		t.Errorf("unavailable: %d", resp.Code)
	}
}
