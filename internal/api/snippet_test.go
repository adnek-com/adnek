package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/sites"
)

// U-01: getSite carries the one snippet, with the site's consent attributes.
func TestGetSiteSnippet(t *testing.T) {
	store := fakePrivacy{}
	api := newTestAPIWith(t, Options{Privacy: store, BaseURL: "https://adnek.example.net"})
	for mode, want := range map[string]string{
		sites.ConsentRequired:   `<script defer src="https://adnek.example.net/adnek.js" data-site="1" data-require-consent="true" data-heartbeat="0" data-domains="a.example"></script>`,
		sites.ConsentCookieless: `<script defer src="https://adnek.example.net/adnek.js" data-site="1" data-cookieless="true" data-heartbeat="0" data-domains="a.example"></script>`,
	} {
		p := sites.DefaultPrivacy()
		p.ConsentMode = mode
		store[1] = p
		resp := api.Get("/api/v1/sites/1", bearer("org1"))
		var got Site
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &got) != nil {
			t.Fatalf("%s: %d %s", mode, resp.Code, resp.Body)
		}
		if got.Snippet != want {
			t.Errorf("%s: snippet\n got %s\nwant %s", mode, got.Snippet, want)
		}
	}
	// Listings leave it out.
	if resp := api.Get("/api/v1/sites", bearer("org1")); resp.Code != http.StatusOK || strings.Contains(resp.Body.String(), `"snippet"`) {
		t.Errorf("list: %d %s", resp.Code, resp.Body)
	}
}
