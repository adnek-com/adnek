//go:build integration

package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// TestIngestCredentialsEndToEnd runs the full process: a publishable key created over REST admits events to a site
// that turned "accept events without a key" off, anonymous events are dropped there (no_key), a revoked key is
// rejected at once in the process that revoked it, and a service token with ingest:write found in Postgres by the
// collector's registry writes server events with a visitor override, while a token without it gets 401.
func TestIngestCredentialsEndToEnd(t *testing.T) {
	s := startStack(t)
	org, err := s.db.CreateOrg(s.ctx, "Ingest")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.db.AddSite(s.ctx, org.ID, sites.Site{Name: "Shop", Domain: "www.ingest.test"})
	if err != nil {
		t.Fatal(err)
	}
	owner := s.member("owner@ingest.test", org.ID, authz.RoleOwner)
	c := cred{cookie: s.login("owner@ingest.test")}
	keysPath := fmt.Sprintf("/api/v1/sites/%d/keys", site.ID)
	k := s.must(http.StatusCreated, s.do(c, http.MethodPost, keysPath, map[string]any{"name": "Web"}))
	plain := k.str("key")
	s.must(http.StatusOK, s.do(c, http.MethodPatch, fmt.Sprintf("/api/v1/sites/%d/privacy", site.ID), map[string]any{"accept_without_key": false}))

	ev := fmt.Sprintf(`{"site":%d,"type":"pageview","url":"https://www.ingest.test/"}`, site.ID)
	post := func(path, auth string) resp {
		t.Helper()
		var body map[string]any
		_ = json.Unmarshal([]byte(ev), &body)
		return s.do(cred{bearer: auth}, http.MethodPost, path, body, "User-Agent: "+groupUA)
	}
	if r := post("/api/v1/ingest/events?adnek_debug=1", ""); r.code != http.StatusAccepted || r.header.Get("X-Adnek-Drop") != "no_key" {
		t.Errorf("anonymous: %d %q", r.code, r.header.Get("X-Adnek-Drop"))
	}
	if r := post("/api/v1/ingest/events?adnek_debug=1&key="+plain, ""); r.code != http.StatusAccepted || r.header.Get("X-Adnek-Drop") != "" {
		t.Errorf("with key: %d %q %s", r.code, r.header.Get("X-Adnek-Drop"), r.raw)
	}
	if r := post("/api/event?key="+plain, ""); r.code != http.StatusAccepted {
		t.Errorf("key on /api/event: %d %s", r.code, r.raw)
	}
	list := s.must(http.StatusOK, s.do(c, http.MethodGet, keysPath, nil)).raw
	if want := fmt.Sprintf(`"last4":"%s"`, plain[50:]); !strings.Contains(list, want) {
		t.Errorf("list %s", list)
	}
	s.must(http.StatusNoContent, s.do(c, http.MethodDelete, fmt.Sprintf("%s/%d", keysPath, k.num("id")), nil))
	if r := post("/api/v1/ingest/events?key="+plain, ""); r.code != http.StatusBadRequest {
		t.Errorf("revoked key: %d %s", r.code, r.raw)
	}

	// Service tokens: the registry loads the ingest token on its first use (refresh on a miss).
	sa, err := s.db.CreateServiceAccount(s.ctx, iam.ServiceAccount{OrgID: org.ID, Name: "backend", Kind: "integration", Role: authz.RoleAdmin, CreatedBy: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	token := func(name string, scopes ...authz.Permission) string {
		t.Helper()
		plain := iam.NewToken(iam.PrefixService)
		if _, err := s.db.CreateToken(s.ctx, iam.Token{OrgID: org.ID, Name: name, Kind: iam.TokenKindService, ServiceAccountID: sa.ID,
			Hash: iam.HashToken(plain), Last4: plain[50:], Scopes: scopes, CreatedBy: owner.ID}); err != nil {
			t.Fatal(err)
		}
		return plain
	}
	ingest, stats := token("ingest", authz.IngestWrite), token("stats", authz.StatsRead)
	ev = fmt.Sprintf(`{"site":%d,"type":"exception","name":"PaymentError","url":"https://api.other.test/pay?x=1","ip":"203.0.113.9","ua":%q}`, site.ID, groupUA)
	// A miss reloads the registry at most every 2 s (sites.MissRefreshInterval); the revoked key above just used one.
	eventually(t, 10*time.Second, func() error {
		if r := post("/api/v1/ingest/events?adnek_debug=1", ingest); r.code != http.StatusAccepted || r.header.Get("X-Adnek-Drop") != "" {
			return fmt.Errorf("ingest token: %d %q %s", r.code, r.header.Get("X-Adnek-Drop"), r.raw)
		}
		return nil
	})
	if r := post("/api/v1/ingest/events", stats); r.code != http.StatusUnauthorized {
		t.Errorf("token without ingest:write: %d %s", r.code, r.raw)
	}
	if r := post("/api/v1/ingest/events", ""); r.code != http.StatusBadRequest {
		t.Errorf("overrides without a token: %d %s", r.code, r.raw)
	}
}
