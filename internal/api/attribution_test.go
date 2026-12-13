package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// fakeChannelRules is an in-memory ChannelRuleStore.
type fakeChannelRules map[uint32][]sites.ChannelRule

func (f fakeChannelRules) ChannelRules(_ context.Context, orgID uint32) ([]sites.ChannelRule, error) {
	return f[orgID], nil
}

func (f fakeChannelRules) SetChannelRules(_ context.Context, orgID uint32, rules []sites.ChannelRule) error {
	f[orgID] = rules
	return nil
}

// rulesVerifier adds an org admin token with org:manage to the test tokens.
type rulesVerifier struct{ testVerifier }

func (v rulesVerifier) VerifyToken(ctx context.Context, tok string) (authz.Principal, error) {
	if tok == "manager" {
		return svcToken(1, authz.StatsRead, authz.OrgRead, authz.OrgManage), nil
	}
	return v.testVerifier.VerifyToken(ctx, tok)
}

func TestChannelRulesAPI(t *testing.T) {
	store := fakeChannelRules{2: {{Name: "Foreign", Conditions: []sites.ChannelCondition{{Field: "utm_medium", Op: "eq", Value: "x"}}}}}
	var changed []uint32
	o := Options{ChannelRules: store, ChannelRulesChanged: func(org uint32) { changed = append(changed, org) }}
	o.Sites, o.Auth, o.Version = testSites, auth.New(rulesVerifier{}, nil), "test"
	api := humatest.Wrap(t, Register(http.NewServeMux(), o))

	body := map[string]any{"rules": []map[string]any{
		{"name": " Influencer ", "conditions": []map[string]string{{"field": "utm_medium", "op": "eq", "value": "influencer"}}},
		{"name": "Newsletter", "conditions": []map[string]string{{"field": "referrer_host", "op": "ends_with", "value": ".substack.com"}}},
	}}
	if resp := api.Put("/api/v1/orgs/1/channel-rules", bearer("writer"), body); resp.Code != http.StatusForbidden {
		t.Fatalf("without org:manage: %d %s", resp.Code, resp.Body)
	}
	resp := api.Put("/api/v1/orgs/1/channel-rules", bearer("manager"), body)
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"name":"Influencer"`) {
		t.Fatalf("put: %d %s", resp.Code, resp.Body)
	}
	for name, b := range map[string]map[string]any{
		"bad field": {"rules": []map[string]any{{"name": "x", "conditions": []map[string]string{{"field": "path", "op": "eq", "value": "x"}}}}},
		"bad op":    {"rules": []map[string]any{{"name": "x", "conditions": []map[string]string{{"field": "utm_source", "op": "matches", "value": "x"}}}}},
		"no conds":  {"rules": []map[string]any{{"name": "x", "conditions": []map[string]string{}}}},
		"blank":     {"rules": []map[string]any{{"name": "  ", "conditions": []map[string]string{{"field": "utm_source", "op": "eq", "value": "x"}}}}},
	} {
		if resp := api.Put("/api/v1/orgs/1/channel-rules", bearer("manager"), b); resp.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, resp.Code, resp.Body)
		}
	}
	resp = api.Get("/api/v1/orgs/1/channel-rules", bearer("org1"))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"ends_with"`) || strings.Contains(resp.Body.String(), "Foreign") {
		t.Fatalf("get: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Get("/api/v1/orgs/2/channel-rules", bearer("org1")); resp.Code != http.StatusNotFound && resp.Code != http.StatusForbidden {
		t.Fatalf("foreign org: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Put("/api/v1/orgs/2/channel-rules", bearer("manager"), body); resp.Code != http.StatusNotFound && resp.Code != http.StatusForbidden {
		t.Fatalf("foreign put: %d", resp.Code)
	}
	if store[2][0].Name != "Foreign" {
		t.Fatal("foreign rules changed")
	}
	if !slices.Equal(changed, []uint32{1}) {
		t.Errorf("ChannelRulesChanged = %v", changed)
	}
}

func TestAttributionAPI(t *testing.T) {
	var gotOrg uint32
	var gotSites []uint32
	var gotQ semantic.AttributionQuery
	o := Options{Attribution: func(_ context.Context, orgID uint32, siteIDs []uint32, q semantic.AttributionQuery) (*semantic.Attribution, error) {
		gotOrg, gotSites, gotQ = orgID, siteIDs, q
		if q.Model == "nope" {
			return nil, semantic.ErrInvalidQuery
		}
		return &semantic.Attribution{Model: "linear", Rows: []semantic.AttributionRow{{Value: "search", Conversions: 1.5}}}, nil
	}}
	api := newTestAPIWith(t, o)
	resp := api.Post("/api/v1/sites/3/attribution", bearer("org1"), map[string]any{"from": "2026-03-01", "to": "2026-03-31", "model": "linear", "lookback_days": 90})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"conversions":1.5`) {
		t.Fatalf("attribution: %d %s", resp.Code, resp.Body)
	}
	if gotOrg != 1 || !slices.Equal(gotSites, []uint32{3}) || gotQ.Timezone != "Europe/Berlin" || gotQ.Lookback != 90 {
		t.Fatalf("org %d sites %v query %+v", gotOrg, gotSites, gotQ)
	}
	if resp := api.Post("/api/v1/sites/1/attribution", bearer("org1"), map[string]any{"from": "2026-03-01", "to": "2026-03-31", "lookback_days": 60}); resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("lookback 60: %d", resp.Code)
	}
	if resp := api.Post("/api/v1/sites/2/attribution", bearer("org1"), map[string]any{"from": "2026-03-01", "to": "2026-03-31"}); resp.Code != http.StatusNotFound {
		t.Fatalf("foreign site: %d", resp.Code)
	}
}
