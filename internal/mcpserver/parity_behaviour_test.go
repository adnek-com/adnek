package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// backendLog records what the transports hand to the semantic layer, as JSON, so REST and MCP can be compared.
type backendLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *backendLog) add(v ...any) {
	b, _ := json.Marshal(v)
	l.mu.Lock()
	l.calls = append(l.calls, string(b))
	l.mu.Unlock()
}

func (l *backendLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.calls
	l.calls = nil
	return c
}

func (l *backendLog) Run(_ context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	l.add("run", s, q)
	return &semantic.Result{Totals: map[string]any{}}, nil
}

func (l *backendLog) Visits(_ context.Context, org, site uint32, q semantic.VisitsQuery) (*semantic.VisitList, error) {
	l.add("visits", org, site, q)
	return &semantic.VisitList{Visits: []semantic.Visit{}}, nil
}

func (l *backendLog) Visit(context.Context, uint32, uint32, string) (*semantic.VisitDetail, uint64, error) {
	return nil, 0, errors.New("not used")
}

func (l *backendLog) Visitor(context.Context, uint32, uint32, string) (*semantic.VisitorProfile, uint64, error) {
	return nil, 0, errors.New("not used")
}

func (l *backendLog) User(context.Context, uint32, uint32, string) (*semantic.UserProfile, error) {
	return nil, errors.New("not used")
}

// parityFunnels holds funnel 7 of site 1.
type parityFunnels struct{}

func (parityFunnels) ListFunnelsBySite(context.Context, uint32, uint32) ([]sites.Funnel, error) {
	return nil, nil
}

func (parityFunnels) GetFunnel(_ context.Context, org, site uint32, id int64) (sites.Funnel, error) {
	if org != 1 || site != 1 || id != 7 {
		return sites.Funnel{}, sites.ErrFunnelNotFound
	}
	return sites.Funnel{ID: 7, OrgID: 1, SiteID: 1, Name: "Signup", FunnelDefinition: sites.FunnelDefinition{
		Steps: []sites.FunnelStep{{Type: "path_equals", Value: "/"}, {Type: "path_equals", Value: "/signup"}}}}, nil
}

func (parityFunnels) CreateFunnel(context.Context, sites.Funnel) (sites.Funnel, error) {
	return sites.Funnel{}, errors.New("read only")
}

func (parityFunnels) UpdateFunnel(context.Context, sites.Funnel) (sites.Funnel, error) {
	return sites.Funnel{}, errors.New("read only")
}

func (parityFunnels) DeleteFunnel(context.Context, uint32, uint32, int64) error {
	return errors.New("read only")
}

// TestReadParityBehaviour (MCPA-12): high-risk read tools and their REST twins, over the same fakes and tokens, agree
// on whether a request is answered or refused, and when answered hand the semantic layer the same scope and query
// (defaults such as the period and the time zone, visitor-level access, group expansion).
func TestReadParityBehaviour(t *testing.T) {
	l := &backendLog{}
	ss := fakeSites{
		1: {{ID: 1, OrgID: 1, Name: "Site A", Timezone: "Europe/Berlin", VisitorLogEnabled: true}, {ID: 3, OrgID: 1, Name: "Site C", Timezone: "UTC"}},
		2: {{ID: 2, OrgID: 2, Name: "Site B", Timezone: "UTC"}},
	}
	cat := semantic.DefaultCatalog()
	transitions := func(_ context.Context, s semantic.Scope, q semantic.TransitionsQuery) (*semantic.Transitions, error) {
		l.add("transitions", s, q)
		return &semantic.Transitions{}, nil
	}
	errorGroups := func(_ context.Context, org, site uint32, q semantic.ErrorGroupQuery) ([]semantic.ErrorGroup, error) {
		l.add("error_groups", org, site, q)
		return nil, nil
	}
	runFunnel := func(_ context.Context, s semantic.Scope, def sites.FunnelDefinition, q semantic.FunnelRun) (*semantic.FunnelResult, error) {
		l.add("funnel", s, def, q)
		return &semantic.FunnelResult{}, nil
	}
	bots := func(_ context.Context, org, site uint32, q semantic.BotsQuery) (*semantic.BotsReport, error) {
		l.add("bots", org, site, q)
		return &semantic.BotsReport{}, nil
	}
	aiTraffic := func(_ context.Context, org, site uint32, q semantic.AITrafficQuery) (*semantic.AITrafficReport, error) {
		l.add("ai_traffic", org, site, q)
		return &semantic.AITrafficReport{}, nil
	}
	paths := func(_ context.Context, s semantic.Scope, q semantic.PathsQuery) (*semantic.Paths, error) {
		l.add("paths", s, q)
		return &semantic.Paths{}, nil
	}
	retention := func(_ context.Context, s semantic.Scope, q semantic.RetentionQuery) (*semantic.RetentionResult, error) {
		l.add("retention", s, q)
		return &semantic.RetentionResult{}, nil
	}
	mux := http.NewServeMux()
	api.Register(mux, api.Options{Sites: ss, Engine: l, Catalog: cat, Auth: testAuth, Version: "test", Transitions: transitions,
		ErrorGroups: errorGroups, Funnels: parityFunnels{}, RunFunnel: runFunnel, Bots: bots, AITraffic: aiTraffic, Paths: paths,
		Retention: retention, Visits: l})
	rest := httptest.NewServer(mux)
	t.Cleanup(rest.Close)
	mcpSrv := httptest.NewServer(Handler(Options{Sites: ss, Engine: l, Catalog: cat, Auth: testAuth, Version: "test", Transitions: transitions,
		ErrorGroups: errorGroups, Funnels: parityFunnels{}, RunFunnel: runFunnel, Bots: bots, AITraffic: aiTraffic, Paths: paths,
		Retention: retention, Visits: l}))
	t.Cleanup(mcpSrv.Close)
	sessions := map[string]*mcp.ClientSession{"org1": connect(t, mcpSrv.URL, "org1"), "visits": connect(t, mcpSrv.URL, "visits")}

	period := map[string]any{"from": "2026-03-01", "to": "2026-03-07"}
	with := func(m map[string]any, kv ...any) map[string]any {
		out := map[string]any{}
		for k, v := range m {
			out[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			out[kv[i].(string)] = kv[i+1]
		}
		return out
	}
	// What MCP sets on purpose: query pages its rows (a default sort, limit+1 for next_cursor); list_error_groups
	// returns 20 groups by default for compact results (REST: the semantic default, 100).
	byDesign := map[string][]string{"query": {"sort", "limit"}, "list_error_groups": {"Limit"}}
	many := make([]int, semantic.MaxSites+1)
	for _, c := range []struct {
		name, token, tool string
		args              map[string]any
		method, path      string // REST; a GET sends args as the query string, anything else as the body
		body              map[string]any
		ok                bool
	}{
		{"query", "org1", "query", with(period, "site_ids", []int{1}, "metrics", []string{"visitors"}),
			"POST", "/api/v1/query", with(period, "site_ids", []int{1}, "metrics", []string{"visitors"}), true},
		{"query, visitor level", "visits", "query", with(period, "site_ids", []int{1}, "metrics", []string{"visitors"}),
			"POST", "/api/v1/query", with(period, "site_ids", []int{1}, "metrics", []string{"visitors"}), true},
		{"query, another org's site", "org1", "query", with(period, "site_ids", []int{2}, "metrics", []string{"visitors"}),
			"POST", "/api/v1/query", with(period, "site_ids", []int{2}, "metrics", []string{"visitors"}), false},
		{"query, too many sites", "org1", "query", with(period, "site_ids", many, "metrics", []string{"visitors"}),
			"POST", "/api/v1/query", with(period, "site_ids", many, "metrics", []string{"visitors"}), false},
		{"transitions", "org1", "get_transitions", with(period, "site_id", 1, "page", "/"),
			"POST", "/api/v1/sites/1/transitions", with(period, "page", "/"), true},
		{"transitions, visitor level", "visits", "get_transitions", with(period, "site_id", 1, "page", "/"),
			"POST", "/api/v1/sites/1/transitions", with(period, "page", "/"), true},
		{"transitions, another org's site", "org1", "get_transitions", with(period, "site_id", 2, "page", "/"),
			"POST", "/api/v1/sites/2/transitions", with(period, "page", "/"), false},
		{"error groups", "org1", "list_error_groups", with(period, "site_id", 1), "GET", "/api/v1/sites/1/error-groups", period, true},
		{"error groups, default period", "org1", "list_error_groups", map[string]any{"site_id": 1}, "GET", "/api/v1/sites/1/error-groups", nil, true},
		{"error groups, unknown source", "org1", "list_error_groups", with(period, "site_id", 1, "source", "nope"),
			"GET", "/api/v1/sites/1/error-groups", with(period, "source", "nope"), false},
		{"visits", "visits", "list_visits", with(period, "site_id", 1), "GET", "/api/v1/sites/1/visits", period, true},
		{"visits without visits:read", "org1", "list_visits", with(period, "site_id", 1), "GET", "/api/v1/sites/1/visits", period, false},
		{"bots", "org1", "get_bots", with(period, "site_id", 1), "GET", "/api/v1/sites/1/bots", period, true},
		{"ai traffic", "org1", "get_ai_traffic", with(period, "site_id", 3), "GET", "/api/v1/sites/3/ai-traffic", period, true},
		{"paths", "org1", "get_paths", with(period, "site_id", 1), "POST", "/api/v1/sites/1/paths", period, true},
		{"retention", "org1", "get_retention", with(period, "site_id", 1), "POST", "/api/v1/sites/1/retention", period, true},
		{"funnel", "org1", "run_funnel", with(period, "site_id", 1, "funnel_id", 7), "POST", "/api/v1/sites/1/funnels/7/run", period, true},
		{"unknown funnel", "org1", "run_funnel", with(period, "site_id", 1, "funnel_id", 8), "POST", "/api/v1/sites/1/funnels/8/run", period, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			l.take()
			status, text := restCall(t, rest.URL, c.token, c.method, c.path, c.body)
			restCalls := l.take()
			if restOK := status < 300; restOK != c.ok || status >= 500 {
				t.Fatalf("REST %s %s: %d %s, want ok %v", c.method, c.path, status, text, c.ok)
			}
			res, err := sessions[c.token].CallTool(t.Context(), &mcp.CallToolParams{Name: c.tool, Arguments: c.args})
			mcpCalls := l.take()
			if mcpOK := err == nil && !res.IsError; mcpOK != c.ok {
				t.Fatalf("MCP %s: %v %+v, want ok %v (REST answered %d)", c.tool, err, res, c.ok, status)
			}
			if c.ok && len(restCalls) == 0 {
				t.Fatal("REST answered without the semantic layer: nothing to compare")
			}
			if a, b := normalized(restCalls, byDesign[c.tool]), normalized(mcpCalls, byDesign[c.tool]); a != b {
				t.Errorf("the semantic layer got\nREST %s\nMCP  %s", a, b)
			}
		})
	}
}

// restCall sends a REST request with the bearer token and returns the status and body.
func restCall(t *testing.T, base, token, method, path string, args map[string]any) (int, string) {
	t.Helper()
	var body *strings.Reader
	if method == http.MethodGet {
		var q []string
		for k, v := range args {
			q = append(q, k+"="+fmt.Sprint(v))
		}
		if len(q) > 0 {
			path += "?" + strings.Join(q, "&")
		}
		body = strings.NewReader("")
	} else {
		b, _ := json.Marshal(args)
		body = strings.NewReader(string(b))
	}
	req, _ := http.NewRequestWithContext(t.Context(), method, base+path, body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// normalized joins recorded calls with the keys drop removed from their objects.
func normalized(calls []string, drop []string) string {
	out := make([]string, len(calls))
	for i, c := range calls {
		var parts []any
		_ = json.Unmarshal([]byte(c), &parts)
		for _, p := range parts {
			if m, ok := p.(map[string]any); ok {
				for _, k := range drop {
					delete(m, k)
				}
			}
		}
		b, _ := json.Marshal(parts)
		out[i] = string(b)
	}
	return strings.Join(out, "\n")
}
