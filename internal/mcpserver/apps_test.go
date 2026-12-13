package mcpserver

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/semantic"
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
	if cols, _ := res.Meta["io.adnek/untrusted_columns"].([]any); len(cols) != 4 {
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
