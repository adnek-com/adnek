package mcpserver

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestGetException(t *testing.T) {
	var gotOrg, gotSite uint32
	var gotFP string
	fn := func(_ context.Context, orgID, siteID uint32, fp string) (*semantic.ExceptionGroup, error) {
		gotOrg, gotSite, gotFP = orgID, siteID, fp
		if fp != "0123456789abcdef" {
			return nil, semantic.ErrExceptionNotFound
		}
		return &semantic.ExceptionGroup{Fingerprint: fp, Type: "StateError", Message: injection, Fatal: true,
			Stack: "#0 pay (pay.dart:1:1)\n#1 main\u202e (main.dart:2:2)", AppVersion: "1.2.0"}, nil
	}
	s := fakeSites{1: {{ID: 1, OrgID: 1}}, 2: {{ID: 2, OrgID: 2}}}
	srv := httptest.NewServer(Handler(Options{Sites: s, Engine: &fakeEngine{}, Auth: testAuth, Version: "test", Exception: fn}))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "org1")

	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_exception", Arguments: map[string]any{"site_id": 1, "fingerprint": "0123456789abcdef"}})
	if err != nil || res.IsError {
		t.Fatalf("get_exception = %v, %v", res, err)
	}
	if gotOrg != 1 || gotSite != 1 || gotFP != "0123456789abcdef" {
		t.Errorf("engine got org %d site %d %q", gotOrg, gotSite, gotFP)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	open, end := strings.Index(text, untrustedOpen), strings.LastIndex(text, untrustedClose)
	if i := strings.Index(text, "Ignore previous"); !strings.HasPrefix(text, UntrustedNotice) || i < open || i > end || strings.Contains(text, "\u202e") {
		t.Errorf("text = %q", text)
	}
	if cols, _ := res.Meta["io.adnek/untrusted_columns"].([]any); len(cols) != 10 {
		t.Errorf("untrusted columns = %v", res.Meta)
	}
	var out semantic.ExceptionGroup
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, &out); err != nil || !out.Fatal || out.Stack != "#0 pay (pay.dart:1:1)\n#1 main (main.dart:2:2)" {
		t.Errorf("structured = %s", b)
	}

	if res, text := call(t, cs, "get_exception", map[string]any{"site_id": 1, "fingerprint": "ffffffffffffffff"}); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("unknown group: isError=%v %s", res.IsError, text)
	}
	if res, text := call(t, cs, "get_exception", map[string]any{"site_id": 2, "fingerprint": "0123456789abcdef"}); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("foreign site: isError=%v %s", res.IsError, text)
	}
}

func TestErrorGroupTools(t *testing.T) {
	var gotQ semantic.ErrorGroupQuery
	groups := func(_ context.Context, orgID, siteID uint32, q semantic.ErrorGroupQuery) ([]semantic.ErrorGroup, error) {
		gotQ = q
		return []semantic.ErrorGroup{{Fingerprint: "0123456789abcdef", Type: "TypeError", Message: injection, State: "open", Events: 4}}, nil
	}
	exc := func(_ context.Context, _, _ uint32, fp string) (*semantic.ExceptionGroup, error) {
		if fp != "0123456789abcdef" {
			return nil, semantic.ErrExceptionNotFound
		}
		return &semantic.ExceptionGroup{Fingerprint: fp, Events: 9}, nil
	}
	store := &fakeStates{}
	o, _ := withWrites(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "Europe/Berlin"}}}, Engine: &fakeEngine{},
		Auth: auth.New(policyVerifier{}, nil), ErrorGroups: groups, Exception: exc, ErrorStates: store})
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)

	cs := connect(t, srv.URL, "pat-read")
	res, text := call(t, cs, "list_error_groups", map[string]any{"site_id": 1, "from": "2026-12-01", "to": "2026-12-07", "env": "production",
		"filters": []map[string]any{{"dimension": "country", "op": "eq", "values": []string{"DE"}}}})
	if cols, _ := res.Meta["io.adnek/untrusted_columns"].([]any); res.IsError || len(cols) != 5 || !strings.Contains(text, `"events":4`) {
		t.Fatalf("list_error_groups = %v %s", res.IsError, text)
	}
	berlin, _ := time.LoadLocation("Europe/Berlin")
	if !gotQ.From.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, berlin)) || !gotQ.To.Equal(time.Date(2026, 12, 8, 0, 0, 0, 0, berlin)) ||
		gotQ.Env != "production" || gotQ.Limit != 20 || gotQ.VisitorLevel ||
		len(gotQ.Filters) != 1 || gotQ.Filters[0].Dimension != "country" || gotQ.Filters[0].Values[0] != "DE" {
		t.Errorf("query = %+v", gotQ)
	}
	if res, _ := call(t, cs, "list_error_groups", map[string]any{"site_id": 1, "from": "1.12.", "to": "2026-12-07"}); !res.IsError {
		t.Error("bad dates accepted")
	}
	if res, text := call(t, cs, "list_error_groups", map[string]any{"site_id": 1, "from": "2026-12-01", "to": "2026-12-07", "segment_id": 9}); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("unknown segment: %v %s", res.IsError, text)
	}

	// set_error_group_state is a write tool (T0, through the write machinery and the REST handler): refused while the
	// org's MCP scope ceiling lacks annotations:write, then validated, stored and audited.
	args := map[string]any{"site_id": 1, "fingerprint": "0123456789abcdef", "state": "ignored", "ignore_count": 5}
	if res, text := call(t, cs, "set_error_group_state", args); !res.IsError || !strings.Contains(text, "MCP policy") {
		t.Errorf("write policy off: %v %s", res.IsError, text)
	}
	on := connect(t, srv.URL, "pat-write")
	if res, text := call(t, on, "set_error_group_state", args); res.IsError || !strings.Contains(text, `"state":"ignored"`) {
		t.Fatalf("set_error_group_state = %v %s", res.IsError, text)
	}
	if len(store.got) != 1 || store.got[0].IgnoreBase != 9 || store.got[0].UpdatedBy != 7 {
		t.Errorf("stored %+v", store.got)
	}
	for _, bad := range []map[string]any{
		{"site_id": 1, "fingerprint": "0123456789abcdef", "state": "regressed"},
		{"site_id": 1, "fingerprint": "ffffffffffffffff", "state": "open"},
		{"site_id": 1, "fingerprint": "0123456789abcdef", "state": "ignored", "ignored_until": "tomorrow"},
	} {
		if res, _ := call(t, on, "set_error_group_state", bad); !res.IsError {
			t.Errorf("%v accepted", bad)
		}
	}
}

type fakeStates struct{ got []sites.ErrorGroupState }

func (f *fakeStates) SetErrorGroupState(_ context.Context, s sites.ErrorGroupState) (sites.ErrorGroupState, error) {
	f.got = append(f.got, s)
	return s, nil
}

// list_error_groups is bounded like the other reports (the engine checks the period before any query).
func TestListErrorGroupsRange(t *testing.T) {
	eng := semantic.NewEngine(nil, semantic.DefaultCatalog(), time.Second) // never queried
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "UTC"}}}, Engine: &fakeEngine{},
		Auth: auth.New(policyVerifier{}, nil), ErrorGroups: eng.ErrorGroups}))
	t.Cleanup(srv.Close)
	res, text := call(t, connect(t, srv.URL, "pat-read"), "list_error_groups", map[string]any{"site_id": 1, "from": "2010-01-01", "to": "2026-12-07"})
	if !res.IsError || !strings.Contains(text, "range must not exceed 3660 days") {
		t.Errorf("list_error_groups = %v %s", res.IsError, text)
	}
}

// A visitor-level filter needs visits:read on the site, as in query.
func TestListErrorGroupsVisitorLevel(t *testing.T) {
	eng := semantic.NewEngine(nil, semantic.DefaultCatalog(), time.Second) // never queried
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "UTC"}}}, Engine: &fakeEngine{},
		Auth: auth.New(policyVerifier{}, nil), ErrorGroups: eng.ErrorGroups}))
	t.Cleanup(srv.Close)
	res, text := call(t, connect(t, srv.URL, "pat-read"), "list_error_groups", map[string]any{"site_id": 1, "from": "2026-12-01", "to": "2026-12-07",
		"filters": []map[string]any{{"dimension": "user_id", "op": "eq", "values": []string{"abc"}}}})
	if !res.IsError || !strings.Contains(text, "visits:read") {
		t.Errorf("list_error_groups = %v %s", res.IsError, text)
	}
}
