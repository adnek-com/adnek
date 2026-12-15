//go:build integration

package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// TestEmbedEndToEnd runs use case 1b on the full server with Postgres and ClickHouse (MCP concept §8): a backend
// sends events with a server property (srv_customer_id) through the ingest token, an owner defines an embed profile
// on it, the backend mints one token per subject with a service token holding embed:mint, and a real MCP client on
// /mcp/embed sees only its subject's data, in every tool, comparison and time series. A visitor cannot claim a
// subject, a leaked mint key cannot widen a token, and disabling the profile or revoking the minter stops its tokens.
func TestEmbedEndToEnd(t *testing.T) {
	s := startStack(t)
	org, err := s.db.CreateOrg(s.ctx, "Embed")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.db.AddSite(s.ctx, org.ID, sites.Site{Name: "App", Domain: "www.embed.test"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.db.AddSite(s.ctx, org.ID, sites.Site{Name: "Other", Domain: "other.embed.test"})
	if err != nil {
		t.Fatal(err)
	}
	orgB, err := s.db.CreateOrg(s.ctx, "Embed B")
	if err != nil {
		t.Fatal(err)
	}
	siteB, err := s.db.AddSite(s.ctx, orgB.ID, sites.Site{Name: "B", Domain: "b.embed.test"})
	if err != nil {
		t.Fatal(err)
	}
	owner := s.member("owner@embed.test", org.ID, authz.RoleOwner)
	s.member("owner@b.embed.test", orgB.ID, authz.RoleOwner)
	c := cred{cookie: s.login("owner@embed.test")}
	cB := cred{cookie: s.login("owner@b.embed.test")}

	// --- Server events: 3 visits of customer c-a, 5 of c-b (one ip each); a browser claiming c-a is not believed.
	sa, err := s.db.CreateServiceAccount(s.ctx, iam.ServiceAccount{OrgID: org.ID, Name: "backend", Kind: "integration", Role: authz.RoleAdmin, CreatedBy: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	ingest := iam.NewToken(iam.PrefixService)
	if _, err := s.db.CreateToken(s.ctx, iam.Token{OrgID: org.ID, Name: "ingest", Kind: iam.TokenKindService, ServiceAccountID: sa.ID,
		Hash: iam.HashToken(ingest), Last4: ingest[50:], Scopes: []authz.Permission{authz.IngestWrite}, CreatedBy: owner.ID}); err != nil {
		t.Fatal(err)
	}
	var evs []map[string]any
	for i, sub := range []string{"c-a", "c-a", "c-a", "c-b", "c-b", "c-b", "c-b", "c-b"} {
		evs = append(evs, map[string]any{"site": site.ID, "type": "event", "name": "report_viewed", "url": "https://www.embed.test/reports",
			"ip": fmt.Sprintf("203.0.113.%d", i+1), "ua": groupUA, "props": map[string]string{"srv_customer_id": sub}})
	}
	browser := map[string]any{"site": site.ID, "type": "event", "name": "report_viewed", "url": "https://www.embed.test/reports",
		"props": map[string]string{"srv_customer_id": "c-a"}}
	// A browser sends one event claiming c-a: kept, without srv_ (it also makes the collector load the new site).
	eventually(t, 10*time.Second, func() error {
		if r := s.do(cred{}, http.MethodPost, "/api/event", browser, "User-Agent: "+groupUA); r.code != http.StatusAccepted {
			return fmt.Errorf("browser event: %d %s", r.code, r.raw)
		}
		return nil
	})
	if r := s.do(cred{}, http.MethodPost, "/api/v1/ingest/events", browser, "User-Agent: "+groupUA); r.code != http.StatusBadRequest {
		t.Errorf("srv_ property without a token on /api/v1/ingest/events: %d %s", r.code, r.raw)
	}
	eventually(t, 10*time.Second, func() error { // the collector's registry loads the new token on a miss
		if r := s.do(cred{bearer: ingest}, http.MethodPost, "/api/v1/ingest/events", evs); r.code != http.StatusAccepted {
			return fmt.Errorf("ingest: %d %s", r.code, r.raw)
		}
		return nil
	})
	today := time.Now().UTC().Format(time.DateOnly)
	eventually(t, 30*time.Second, func() error {
		r := s.do(c, http.MethodPost, "/api/v1/query", map[string]any{"site_ids": []uint32{site.ID}, "from": today, "to": today, "metrics": []string{"visits"}})
		if !strings.Contains(r.raw, `"rows":[[9]]`) {
			return fmt.Errorf("all visits: %s", r.raw)
		}
		return nil
	})

	// --- Profiles: owners and admins in a fresh browser session; trusted dimension; never visitor or error_text.
	pp := fmt.Sprintf("/api/v1/orgs/%d/embed-profiles", org.ID)
	good := map[string]any{"name": "Customers", "site_ids": []uint32{site.ID}, "filter_dimension": "props.srv_customer_id", "quota_per_min": 100}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for kk, vv := range good {
			m[kk] = vv
		}
		m[k] = v
		return m
	}
	for name, body := range map[string]map[string]any{
		"browser property":    with("filter_dimension", "props.customer_id"),
		"user id":             with("filter_dimension", "user_id"),
		"visitor class":       with("classes", []string{"aggregate", "visitor"}),
		"error_text class":    with("classes", []string{"error_text"}),
		"other org's site":    with("site_ids", []uint32{siteB.ID}),
		"non-embed tool":      with("tools", []string{"list_visits"}),
		"lifetime of 2 hours": with("ttl_minutes", 120),
	} {
		if r := s.do(c, http.MethodPost, pp, body); r.code != http.StatusUnprocessableEntity {
			t.Errorf("profile with %s: %d %s", name, r.code, r.raw)
		}
	}
	pat := s.must(http.StatusCreated, s.do(c, http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": org.ID, "name": "p",
		"scopes": []string{"stats:read"}})).str("token")
	if r := s.do(cred{bearer: pat}, http.MethodPost, pp, good); r.code != http.StatusForbidden {
		t.Errorf("profile with a token: %d %s", r.code, r.raw)
	}
	// The events above are newer than the migration plus its rollout day: no warning.
	if _, err := s.db.Pool.Exec(s.ctx, `UPDATE goose_db_version SET tstamp = tstamp - interval '2 days' WHERE version_id = 116`); err != nil {
		t.Fatal(err)
	}
	profile := s.must(http.StatusCreated, s.do(c, http.MethodPost, pp, good))
	pid := profile.num("id")
	if profile.num("ttl_minutes") != 15 || !strings.Contains(profile.raw, `"classes":["aggregate"]`) || strings.Contains(profile.raw, "legacy_data") {
		t.Errorf("profile defaults: %s", profile.raw)
	}
	// srv_customer_id data from before the trusted-prefix rule or its rollout day (the migration moved back to just
	// before the events) may come from browsers: saving the sites or the dimension says so; disabling does not check.
	if _, err := s.db.Pool.Exec(s.ctx, `UPDATE goose_db_version SET tstamp = tstamp + interval '2 days' WHERE version_id = 116`); err != nil {
		t.Fatal(err)
	}
	pp1 := fmt.Sprintf("%s/%d", pp, profile.num("id"))
	if r := s.must(http.StatusOK, s.do(c, http.MethodPatch, pp1, map[string]any{"site_ids": []uint32{site.ID}})); !strings.Contains(r.raw, `"legacy_data":"found"`) {
		t.Errorf("legacy srv_ data: %s", r.raw)
	}
	if r := s.must(http.StatusOK, s.do(c, http.MethodPatch, pp1, map[string]any{"filter_dimension": "props.srv_unused"})); strings.Contains(r.raw, "legacy_data") {
		t.Errorf("legacy data of an unused key: %s", r.raw)
	}
	if _, err := s.db.Pool.Exec(s.ctx, `UPDATE goose_db_version SET tstamp = tstamp - interval '2 days' WHERE version_id = 116`); err != nil {
		t.Fatal(err)
	}
	s.must(http.StatusOK, s.do(c, http.MethodPatch, pp1, map[string]any{"filter_dimension": "props.srv_customer_id"}))
	pidB := s.must(http.StatusCreated, s.do(cB, http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/embed-profiles", orgB.ID),
		map[string]any{"name": "B", "site_ids": []uint32{siteB.ID}, "filter_dimension": "props.srv_customer_id"})).num("id")
	if r := s.do(cB, http.MethodGet, pp, nil); r.code < 400 || strings.Contains(r.raw, "Customers") {
		t.Errorf("org B lists org A's profiles: %d %s", r.code, r.raw)
	}

	// --- Minting: service tokens with embed:mint only; the minter chooses only the subject.
	if r := s.do(c, http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": org.ID, "name": "m", "scopes": []string{"embed:mint"}}); r.code != http.StatusUnprocessableEntity {
		t.Errorf("personal token with embed:mint: %d %s", r.code, r.raw)
	}
	tp := fmt.Sprintf("/api/v1/orgs/%d/service-accounts/%d/tokens", org.ID, sa.ID)
	minterRes := s.must(http.StatusCreated, s.do(c, http.MethodPost, tp, map[string]any{"name": "mint", "scopes": []string{"embed:mint"}}))
	minter := cred{bearer: minterRes.str("token")}
	statsTok := cred{bearer: s.must(http.StatusCreated, s.do(c, http.MethodPost, tp, map[string]any{"name": "stats", "scopes": []string{"stats:read"}})).str("token")}
	mint := func(cr cred, body map[string]any) resp {
		return s.do(cr, http.MethodPost, "/api/v1/embed-tokens", body)
	}
	for name, body := range map[string]map[string]any{
		"a filter":         {"profile_id": pid, "subject": "c-a", "filter_dimension": "props.srv_other"},
		"sites":            {"profile_id": pid, "subject": "c-a", "site_ids": []uint32{other.ID}},
		"tools":            {"profile_id": pid, "subject": "c-a", "tools": []string{"list_visits"}},
		"a bad subject":    {"profile_id": pid, "subject": "c a"},
		"an empty subject": {"profile_id": pid, "subject": ""},
	} {
		if r := mint(minter, body); r.code != http.StatusUnprocessableEntity {
			t.Errorf("mint with %s: %d %s", name, r.code, r.raw)
		}
	}
	if r := mint(statsTok, map[string]any{"profile_id": pid, "subject": "c-a"}); r.code != http.StatusForbidden {
		t.Errorf("mint without embed:mint: %d %s", r.code, r.raw)
	}
	if r := mint(c, map[string]any{"profile_id": pid, "subject": "c-a"}); r.code != http.StatusForbidden {
		t.Errorf("mint with a session: %d %s", r.code, r.raw)
	}
	if r := mint(minter, map[string]any{"profile_id": pidB, "subject": "c-a"}); r.code != http.StatusNotFound {
		t.Errorf("mint for org B's profile: %d %s", r.code, r.raw)
	}
	tokA := s.must(http.StatusCreated, mint(minter, map[string]any{"profile_id": pid, "subject": "c-a"}))
	if !strings.HasPrefix(tokA.str("token"), iam.PrefixEmbed) || tokA.str("mcp_url") != s.base+"/mcp/embed" {
		t.Fatalf("minted %s", tokA.raw)
	}
	tokB := s.must(http.StatusCreated, mint(minter, map[string]any{"profile_id": pid, "subject": "c-b"})).str("token")

	// --- /mcp/embed: each subject sees its own visits only, whatever the arguments.
	connect := func(tok, path string) (*mcp.ClientSession, error) {
		return mcp.NewClient(&mcp.Implementation{Name: "embed", Version: "1"}, nil).Connect(s.ctx, &mcp.StreamableClientTransport{
			Endpoint: s.base + path, HTTPClient: &http.Client{Transport: bearer{tok}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	}
	csA, err := connect(tokA.str("token"), "/mcp/embed")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = csA.Close() }()
	csB, err := connect(tokB, "/mcp/embed")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = csB.Close() }()
	callJSON := func(cs *mcp.ClientSession, tool string, args map[string]any) (map[string]any, string) {
		t.Helper()
		res, err := cs.CallTool(s.ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		b, _ := json.Marshal(res.StructuredContent)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		if res.IsError {
			text := ""
			for _, ct := range res.Content {
				if tc, ok := ct.(*mcp.TextContent); ok {
					text += tc.Text
				}
			}
			return nil, text
		}
		return out, string(b)
	}
	tools, err := csA.ListTools(s.ctx, nil)
	if err != nil || len(tools.Tools) != 4 { // query, get_timeseries, get_anomalies, render_chart
		t.Fatalf("tools/list: %v %d", err, len(tools.Tools))
	}
	q := func(kv ...any) map[string]any {
		m := map[string]any{"from": today, "to": today, "metrics": []string{"visits"}}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	for name, c := range map[string]struct {
		cs   *mcp.ClientSession
		args map[string]any
		want string
	}{
		"A":                        {csA, q(), `"rows":[[3]]`},
		"B":                        {csB, q(), `"rows":[[5]]`},
		"A filtering on B":         {csA, q("filters", []map[string]any{{"dimension": "props.srv_customer_id", "op": "eq", "values": []string{"c-b"}}}), `"rows":[[0]]|"rows":[]`},
		"A without itself":         {csA, q("filters", []map[string]any{{"dimension": "props.srv_customer_id", "op": "neq", "values": []string{"c-a"}}}), `"rows":[[0]]|"rows":[]`},
		"A grouped by subject":     {csA, q("dimensions", []string{"props.srv_customer_id"}), `"rows":[["c-a",3]]`},
		"A naming its site":        {csA, q("site_ids", []uint32{site.ID}), `"rows":[[3]]`},
		"B per day with the total": {csB, q("interval", "day", "totals", true), `"totals":{"visits":5}`},
	} {
		_, text := callJSON(c.cs, "query", c.args)
		if !slices.ContainsFunc(strings.Split(c.want, "|"), func(w string) bool { return strings.Contains(text, w) }) {
			t.Errorf("query %s = %s, want %s", name, text, c.want)
		}
	}
	if out, text := callJSON(csA, "query", q("compare_from", today, "compare_to", today)); out == nil ||
		fmt.Sprint(out["rows"]) != "[[3]]" || fmt.Sprint(out["comparison"].(map[string]any)["rows"]) != "[[3]]" {
		t.Errorf("query A with a comparison = %s", text)
	}
	for name, args := range map[string]map[string]any{
		"another site of the org": q("site_ids", []uint32{other.ID}),
		"org B's site":            q("site_ids", []uint32{siteB.ID}),
		"visitor-level dimension": q("dimensions", []string{"visitor_id"}),
	} {
		if out, text := callJSON(csA, "query", args); out != nil {
			t.Errorf("query %s: allowed: %s", name, text)
		}
	}
	if _, text := callJSON(csA, "get_timeseries", map[string]any{"from": today, "to": today, "metrics": []string{"visits"}}); !strings.Contains(text, `"totals":{"visits":3}`) ||
		!strings.Contains(text, `"previous_totals":{"visits":0}`) {
		t.Errorf("get_timeseries A = %s", text)
	}
	if _, text := callJSON(csB, "get_anomalies", map[string]any{"to": today}); !strings.Contains(text, `"anomalies":`) {
		t.Errorf("get_anomalies B = %s", text)
	}
	if _, text := callJSON(csA, "render_chart", q("type", "kpi", "format", "svg")); !strings.Contains(text, `"rows":[[3]]`) {
		t.Errorf("render_chart A = %s", text)
	}

	// --- Audiences: an embed token is no /mcp or REST token, a /mcp token no embed token.
	if _, err := connect(tokA.str("token"), "/mcp"); err == nil {
		t.Error("embed token on /mcp: accepted")
	}
	if r := s.do(cred{bearer: tokA.str("token")}, http.MethodGet, "/api/v1/sites", nil); r.code != http.StatusUnauthorized {
		t.Errorf("embed token on REST: %d", r.code)
	}
	if _, err := connect(pat, "/mcp/embed"); err == nil {
		t.Error("personal token on /mcp/embed: accepted")
	}

	// --- Audit: the subject only as a keyed hash.
	eventually(t, 10*time.Second, func() error {
		var n int
		var leaked bool
		if err := s.db.Pool.QueryRow(s.ctx, `SELECT count(*), coalesce(bool_or(details::text LIKE '%c-a%' OR details::text LIKE '%c-b%'), false)
FROM audit_events WHERE org_id = $1 AND action = 'mcp.tool_called' AND credential_type = 'embed' AND details ? 'embed_subject'`,
			int32(org.ID)).Scan(&n, &leaked); err != nil {
			return err
		}
		if n < 10 || leaked {
			return fmt.Errorf("embed audit entries: %d, raw subject %v", n, leaked)
		}
		return nil
	})

	// --- Quota per subject.
	s.must(http.StatusOK, s.do(c, http.MethodPatch, fmt.Sprintf("%s/%d", pp, pid), map[string]any{"quota_per_min": 2}))
	tokQ := s.must(http.StatusCreated, mint(minter, map[string]any{"profile_id": pid, "subject": "c-quota"})).str("token")
	csQ, err := connect(tokQ, "/mcp/embed")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = csQ.Close() }()
	callJSON(csQ, "query", q())
	callJSON(csQ, "query", q())
	if _, text := callJSON(csQ, "query", q()); !strings.Contains(text, "2 calls per minute") {
		t.Errorf("third call with a quota of 2: %s", text)
	}

	// --- Disabling the profile (no fresh sign-in needed) and revoking the minter stop every token at once.
	s.exec(`UPDATE sessions SET auth_time = now() - interval '11 minutes' WHERE user_id = $1`, owner.ID)
	if r := s.do(c, http.MethodPatch, fmt.Sprintf("%s/%d", pp, pid), map[string]any{"quota_per_min": 50}); r.code != http.StatusUnauthorized {
		t.Errorf("profile change with a stale sign-in: %d %s", r.code, r.raw)
	}
	s.must(http.StatusOK, s.do(c, http.MethodPatch, fmt.Sprintf("%s/%d", pp, pid), map[string]any{"enabled": false}))
	if _, err := csB.ListTools(s.ctx, nil); err == nil {
		t.Error("token of a disabled profile: accepted")
	}
	if r := mint(minter, map[string]any{"profile_id": pid, "subject": "c-a"}); r.code != http.StatusConflict {
		t.Errorf("mint on a disabled profile: %d %s", r.code, r.raw)
	}
	c = cred{cookie: s.login("owner@embed.test")}
	s.must(http.StatusOK, s.do(c, http.MethodPatch, fmt.Sprintf("%s/%d", pp, pid), map[string]any{"enabled": true}))
	if _, err := csB.ListTools(s.ctx, nil); err != nil {
		t.Errorf("token after enabling the profile again: %v", err)
	}

	// --- Minting is limited per service token (300 a minute).
	limited := false
	for i := 0; i < 320 && !limited; i++ {
		r := mint(minter, map[string]any{"profile_id": pid, "subject": fmt.Sprintf("load-%d", i)})
		limited = r.code == http.StatusTooManyRequests && r.header.Get("Retry-After") != ""
		if !limited && r.code != http.StatusCreated {
			t.Fatalf("mint %d: %d %s", i, r.code, r.raw)
		}
	}
	if !limited {
		t.Error("320 mints in a row: no 429")
	}
	// --- Revoking the minter stops its tokens at once.
	minterID := minterRes.num("id")
	s.must(http.StatusNoContent, s.do(c, http.MethodDelete, fmt.Sprintf("%s/%d", tp, minterID), nil))
	if _, err := csB.ListTools(s.ctx, nil); err == nil {
		t.Error("token of a revoked minter: accepted")
	}
}
