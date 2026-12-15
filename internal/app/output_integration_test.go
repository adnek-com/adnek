//go:build integration

package app

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// TestMCPOutputEndToEnd runs the P4 output tools on the full server with Postgres and ClickHouse and a real MCP client
// (MCP concept §11 P4): render_chart draws today's pageviews by page, export_report returns them as CSV (the handle
// path) and as a task (the Tasks extension, polled with tasks/get), the PDF report comes back as a file, the chart app
// is served as an MCP Apps resource, and another credential cannot read the export.
func TestMCPOutputEndToEnd(t *testing.T) {
	s := startStack(t)
	org, err := s.db.CreateOrg(s.ctx, "Output")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.db.AddSite(s.ctx, org.ID, sites.Site{Name: "Shop", Domain: "www.output.test"})
	if err != nil {
		t.Fatal(err)
	}
	s.member("owner@output.test", org.ID, authz.RoleOwner)
	s.member("analyst@output.test", org.ID, authz.RoleAnalyst)
	c := cred{cookie: s.login("owner@output.test")}
	for _, path := range []string{"/", "/", "/pricing", "/<script>alert(1)</script>"} {
		body := map[string]any{"site": site.ID, "type": "pageview", "url": "https://www.output.test" + path}
		eventually(t, 10*time.Second, func() error { // the collector loads the new site on a miss
			if r := s.do(cred{}, http.MethodPost, "/api/event", body, "User-Agent: "+groupUA); r.code != http.StatusAccepted {
				return fmt.Errorf("event: %d %s", r.code, r.raw)
			}
			return nil
		})
	}
	today := time.Now().UTC().Format(time.DateOnly)
	eventually(t, 30*time.Second, func() error {
		r := s.do(c, http.MethodPost, "/api/v1/query", map[string]any{"site_ids": []uint32{site.ID}, "from": today, "to": today, "metrics": []string{"pageviews"}})
		if !strings.Contains(r.raw, `"rows":[[4]]`) {
			return fmt.Errorf("pageviews: %s", r.raw)
		}
		return nil
	})
	pat := s.must(http.StatusCreated, s.do(c, http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": org.ID, "name": "claude",
		"scopes": []string{"stats:read"}})).str("token")
	other := s.must(http.StatusCreated, s.do(cred{cookie: s.login("analyst@output.test")}, http.MethodPost, "/api/v1/me/tokens",
		map[string]any{"org_id": org.ID, "name": "other", "scopes": []string{"stats:read"}})).str("token")
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil).Connect(s.ctx, &mcp.StreamableClientTransport{
		Endpoint: s.base + "/mcp", HTTPClient: &http.Client{Transport: bearer{pat}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	q := map[string]any{"site_ids": []uint32{site.ID}, "from": today, "to": today, "metrics": []string{"pageviews"}, "dimensions": []string{"page"}}
	with := func(kv ...any) map[string]any {
		m := map[string]any{}
		for k, v := range q {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}

	// render_chart: a PNG, the SVG with the page path as escaped text, the data.
	res, err := cs.CallTool(s.ctx, &mcp.CallToolParams{Name: "render_chart", Arguments: with("type", "bar", "title", "Pages today")})
	if err != nil || res.IsError || len(res.Content) != 3 {
		t.Fatalf("render_chart: %v %+v", err, res)
	}
	if img, ok := res.Content[0].(*mcp.ImageContent); !ok || img.MIMEType != "image/png" {
		t.Errorf("render_chart image: %T", res.Content[0])
	} else if _, err := png.Decode(bytes.NewReader(img.Data)); err != nil {
		t.Errorf("png: %v", err)
	}
	if svg := res.Content[1].(*mcp.TextContent).Text; strings.Contains(svg, "<script>") || !strings.Contains(svg, "<svg") {
		t.Errorf("svg label: %.300s", svg)
	}

	// export_report without the Tasks extension: the CSV comes in the result.
	res, err = cs.CallTool(s.ctx, &mcp.CallToolParams{Name: "export_report", Arguments: with("format", "csv")})
	if err != nil || res.IsError || len(res.Content) != 2 {
		t.Fatalf("export_report: %v %+v", err, res)
	}
	file := res.Content[1].(*mcp.EmbeddedResource).Resource
	rows, err := csv.NewReader(bytes.NewReader(file.Blob)).ReadAll()
	if err != nil || len(rows) != 4 || rows[0][0] != "Page" || rows[1][0] != "/" || rows[1][1] != "2" {
		t.Errorf("csv: %v %q", err, rows)
	}
	var out struct {
		ReportID string `json:"report_id"`
	}
	b, _ := json.Marshal(res.StructuredContent)
	_ = json.Unmarshal(b, &out)
	csOther, err := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil).Connect(s.ctx, &mcp.StreamableClientTransport{
		Endpoint: s.base + "/mcp", HTTPClient: &http.Client{Transport: bearer{other}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = csOther.Close() }()
	if r, err := csOther.CallTool(s.ctx, &mcp.CallToolParams{Name: "get_export", Arguments: map[string]any{"report_id": out.ReportID}}); err != nil || !r.IsError {
		t.Errorf("get_export by another member: %v %+v", err, r)
	}

	// PDF report.
	res, err = cs.CallTool(s.ctx, &mcp.CallToolParams{Name: "export_report", Arguments: map[string]any{"format": "pdf", "site_ids": []uint32{site.ID},
		"from": today, "to": today, "title": "Today", "blocks": []map[string]any{{"kind": "kpis", "metrics": []string{"pageviews"}},
			{"kind": "top", "metrics": []string{"pageviews"}, "dimension": "page"}}}})
	if err != nil || res.IsError || !bytes.HasPrefix(res.Content[1].(*mcp.EmbeddedResource).Resource.Blob, []byte("%PDF-")) {
		t.Errorf("pdf: %v %+v", err, res)
	}

	// The Tasks extension: a task, polled to completion.
	task := mcpRPC(t, s.base+"/mcp", pat, "tools/call", map[string]any{"name": "export_report", "arguments": with("format", "xlsx")})
	id, _ := task["taskId"].(string)
	if task["resultType"] != "task" || id == "" {
		t.Fatalf("task: %v", task)
	}
	eventually(t, 30*time.Second, func() error {
		got := mcpRPC(t, s.base+"/mcp", pat, "tasks/get", map[string]any{"taskId": id})
		if got["status"] != "completed" {
			return fmt.Errorf("task: %v", got)
		}
		content := got["result"].(map[string]any)["content"].([]any)
		blob := content[1].(map[string]any)["resource"].(map[string]any)["blob"].(string)
		if x, err := base64.StdEncoding.DecodeString(blob); err != nil || !bytes.HasPrefix(x, []byte("PK")) {
			t.Errorf("xlsx: %v", err)
		}
		return nil
	})

	// The chart app.
	app, err := cs.ReadResource(s.ctx, &mcp.ReadResourceParams{URI: "ui://adnek/chart"})
	if err != nil || app.Contents[0].MIMEType != "text/html;profile=mcp-app" || !strings.Contains(app.Contents[0].Text, "default-src 'none'") {
		t.Errorf("chart app: %v", err)
	}

	// Audit: the calls and the finished files.
	eventually(t, 10*time.Second, func() error {
		var n int
		if err := s.db.Pool.QueryRow(s.ctx, `SELECT count(*) FROM audit_events WHERE org_id = $1 AND action = 'mcp.tool_called'
AND target_id IN ('render_chart', 'export_report')`, int32(org.ID)).Scan(&n); err != nil {
			return err
		}
		if n < 7 { // render_chart, 3 export calls and their 3 files
			return fmt.Errorf("audit entries: %d", n)
		}
		return nil
	})
}

// mcpRPC posts one JSON-RPC request in the 2026-07-28 form, declaring the Tasks extension, and returns its result.
func mcpRPC(t *testing.T, url, tok, method string, params map[string]any) map[string]any {
	t.Helper()
	params["_meta"] = map[string]any{mcp.MetaKeyProtocolVersion: "2026-07-28",
		mcp.MetaKeyClientCapabilities: map[string]any{"extensions": map[string]any{"io.modelcontextprotocol/tasks": map[string]any{}}}}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", method)
	if name, ok := params["name"].(string); ok {
		req.Header.Set("Mcp-Name", name)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		for sc := bufio.NewScanner(bytes.NewReader(raw)); sc.Scan(); {
			if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				raw = []byte(d)
			}
		}
	}
	var msg struct {
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil || msg.Result == nil {
		t.Fatalf("%s: %d %s", method, resp.StatusCode, raw)
	}
	return msg.Result
}
