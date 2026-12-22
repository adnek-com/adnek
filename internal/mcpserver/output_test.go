package mcpserver

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Tests of the P4 output tools: render_chart (charts.go), export_report / get_export with the Tasks extension
// (exports.go) and the chart app (uiapp.go).

const hostileLabel = `<script>alert(1)</script>` + "\u202e"

// outEngine answers any query with three rows (a date per row with an interval, a hostile dimension value in the
// second) and records the scopes it ran with. Metric "slow" waits until its context ends.
type outEngine struct {
	mu     sync.Mutex
	scopes []semantic.Scope
}

func (e *outEngine) Run(ctx context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	e.mu.Lock()
	e.scopes = append(e.scopes, s)
	e.mu.Unlock()
	if slices.Contains(q.Metrics, "slow") {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	res := &semantic.Result{Rows: [][]any{}}
	if q.Interval != "" {
		res.Columns = append(res.Columns, semantic.Column{ID: "date", Kind: "time", Type: "datetime"})
	}
	for _, d := range q.Dimensions {
		res.Columns = append(res.Columns, semantic.Column{ID: d, Kind: "dimension", Type: "string"})
	}
	for _, m := range q.Metrics {
		res.Columns = append(res.Columns, semantic.Column{ID: m, Kind: "metric", Type: "number"})
	}
	for i := range 3 {
		var row []any
		if q.Interval != "" {
			row = append(row, "2026-03-0"+string(rune('1'+i)))
		}
		for range q.Dimensions {
			row = append(row, map[bool]string{true: hostileLabel, false: "Search"}[i == 1])
		}
		for range q.Metrics {
			row = append(row, 100*(i+1))
		}
		res.Rows = append(res.Rows, row)
	}
	return res, nil
}

func (e *outEngine) take() []semantic.Scope {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.scopes
	e.scopes = nil
	return s
}

// outTokens: service tokens of an org 1 admin with stats:read, changed per token.
var outTokens = map[string]func(p *authz.Principal){
	"admin":       func(*authz.Principal) {},
	"other":       func(p *authz.Principal) { p.Cred.ID = 31 }, // same org and role, another credential
	"no-commerce": func(p *authz.Principal) { p.Cred.Restrictions.DenyClasses = []string{"commerce"} },
	"three-days":  func(p *authz.Principal) { p.Cred.Restrictions.MaxRangeDays = 3 },
	"state-only":  func(p *authz.Principal) { p.Cred.Restrictions.Toolsets = []string{"state"} },
	"no-stats":    func(p *authz.Principal) { p.Cred.Scopes = []authz.Permission{authz.SitesRead} },
	"group-viewer": func(p *authz.Principal) { // reads the group 9 (members 1, 3) and site 3, not site 1
		p.Grants = authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleMember}}, Sites: map[uint32]authz.SiteGrant{
			3: {OrgID: 1, Role: authz.SiteRoleViewer}, 9: {OrgID: 1, Role: authz.SiteRoleViewer}}}
	},
}

type outVerifier struct{}

func (outVerifier) VerifyToken(_ context.Context, tok string) (authz.Principal, error) {
	change, ok := outTokens[tok]
	if !ok {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	p := authz.Principal{Kind: authz.KindServiceAccount, ServiceAccountID: 5, OrgID: 1,
		Cred:     authz.Credential{Type: authz.CredServiceToken, ID: 30, Scopes: []authz.Permission{authz.StatsRead}},
		Grants:   authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin}}},
		Policies: map[uint32]authz.OrgPolicy{1: {MCPEnabled: true, MCPScopeCeiling: []authz.Permission{authz.StatsRead}}}}
	change(&p)
	return p, nil
}

func (outVerifier) AuthenticateSession(context.Context, string) (authz.Principal, iam.Session, error) {
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

func outSetup(t *testing.T) (*httptest.Server, *outEngine, *auditSink) {
	t.Helper()
	eng, sink := &outEngine{}, &auditSink{}
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{
		1: {{ID: 1, OrgID: 1, Name: "Site A", Timezone: "UTC"}}, 2: {{ID: 2, OrgID: 2, Name: "Site B", Timezone: "UTC"}},
	}, Engine: eng, Auth: auth.New(outVerifier{}, nil), Audit: &audit.Writer{Store: sink},
		Reports: &notify.Service{Catalog: semantic.DefaultCatalog()}}))
	t.Cleanup(srv.Close)
	return srv, eng, sink
}

var chartArgs = map[string]any{"site_ids": []int{1}, "from": "2026-03-01", "to": "2026-03-03", "metrics": []string{"visitors"},
	"dimensions": []string{"channel"}, "type": "bar"}

// TestRenderChart: a PNG image and the SVG as text in the marked untrusted block, the hostile label drawn as escaped
// text, the data in structuredContent, and the query run with exactly the scope query runs it with.
func TestRenderChart(t *testing.T) {
	srv, eng, _ := outSetup(t)
	cs := connect(t, srv.URL, "no-commerce")
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "render_chart", Arguments: chartArgs})
	if err != nil || res.IsError {
		t.Fatalf("render_chart: %v %+v", err, res)
	}
	chartScopes := eng.take()
	if len(res.Content) != 3 {
		t.Fatalf("content = %d parts, want image, svg, data", len(res.Content))
	}
	img, ok := res.Content[0].(*mcp.ImageContent)
	if !ok || img.MIMEType != "image/png" {
		t.Fatalf("first content %T", res.Content[0])
	}
	if p, err := png.Decode(bytes.NewReader(img.Data)); err != nil || p.Bounds().Dx() != 800 || p.Bounds().Dy() != 400 {
		t.Errorf("png: %v", err)
	}
	svg := res.Content[1].(*mcp.TextContent).Text
	if !strings.HasPrefix(svg, UntrustedNotice) || !strings.Contains(svg, "<svg") || strings.Contains(svg, "<script") ||
		strings.Contains(svg, "\u202e") || !strings.Contains(svg, "&lt;script&gt;alert(1)&lt;/script&gt;") ||
		strings.Count(svg, untrustedClose) != 1 {
		t.Errorf("svg not marked or label not escaped: %.400s", svg)
	}
	if cols, _ := res.Meta["io.adnek/untrusted_columns"].([]any); len(cols) != 1 || cols[0] != "channel" {
		t.Errorf("untrusted columns = %v", res.Meta)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var out ChartOutput
	if json.Unmarshal(b, &out) != nil || out.Rows != 3 || out.Type != "bar" || len(out.Data.Columns) != 2 {
		t.Errorf("structured = %s", b)
	}
	// The same arguments through query: the same scope (sites, denied classes, longest period, row filter, visitor level).
	q := map[string]any{}
	for k, v := range chartArgs {
		if k != "type" {
			q[k] = v
		}
	}
	if r, text := call(t, cs, "query", q); r.IsError {
		t.Fatal(text)
	}
	queryScopes := eng.take()
	if len(chartScopes) != 1 || !reflect.DeepEqual(chartScopes, queryScopes) || !slices.Equal(chartScopes[0].DeniedClasses, []string{"commerce"}) {
		t.Errorf("render_chart scopes %+v, query %+v", chartScopes, queryScopes)
	}

	// svg only, dark; invalid arguments fail before any query.
	if r, text := call(t, cs, "render_chart", merge(chartArgs, "format", "svg", "theme", "dark", "type", "kpi")); r.IsError ||
		len(r.Content) != 2 || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, "#15171a") {
		t.Errorf("svg dark kpi: %s", text)
	}
	for k, v := range map[string][2]any{"type": {"radar", "chart type"}, "width": {5000, "size"}, "theme": {"neon", "theme"},
		"format": {"gif", "format"}} {
		refused(t, cs, "render_chart", merge(chartArgs, k, v[0]), v[1].(string))
	}
	if s := eng.take(); len(s) != 1 { // the svg call only
		t.Errorf("invalid charts ran %d queries", len(s)-1)
	}
	// Restrictions as in query: another org's site, the longest period, the toolset, the scope.
	refused(t, cs, "render_chart", merge(chartArgs, "site_ids", []int{2}), "not found")
	refused(t, connect(t, srv.URL, "three-days"), "render_chart", merge(chartArgs, "to", "2026-03-09"), "at most 3 days")
	refused(t, connect(t, srv.URL, "state-only"), "render_chart", chartArgs, "toolset")
	refused(t, connect(t, srv.URL, "no-stats"), "render_chart", chartArgs, "stats:read")
}

func merge(m map[string]any, kv ...any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	for i := 0; i < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

// TestChartAppLinked: render_chart and query link the chart app in tools/list; the app is listed and readable with
// the MCP Apps MIME type, its CSP hashes match its inline script and style, and it loads nothing; callers who may not
// use render_chart neither see nor read it; /mcp/embed links no app.
func TestChartAppLinked(t *testing.T) {
	srv, _, _ := outSetup(t)
	cs := connect(t, srv.URL, "admin")
	tl, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tl.Tools {
		ui, _ := tool.Meta["ui"].(map[string]any)
		linked := ui["resourceUri"] == chartAppURI
		if want := tool.Name == "render_chart" || tool.Name == "query"; linked != want {
			t.Errorf("%s: app linked %v, want %v", tool.Name, linked, want)
		}
	}
	res, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: chartAppURI})
	if err != nil {
		t.Fatal(err)
	}
	c := res.Contents[0]
	ui, _ := c.Meta["ui"].(map[string]any)
	csp, _ := ui["csp"].(map[string]any)
	if c.MIMEType != "text/html;profile=mcp-app" || csp == nil || res.CacheScope != "private" {
		t.Errorf("app: %s %v %s", c.MIMEType, c.Meta, res.CacheScope)
	}
	page := c.Text
	for _, tag := range []string{"script", "style"} {
		_, rest, _ := strings.Cut(page, "<"+tag+">")
		body, _, _ := strings.Cut(rest, "</"+tag+">")
		sum := sha256.Sum256([]byte(body))
		if !strings.Contains(page, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'") {
			t.Errorf("CSP lacks the hash of the inline %s", tag)
		}
	}
	for _, bad := range []string{"src=", "<link", "innerHTML", "eval(", "{{", "unsafe-inline", "fetch("} {
		if strings.Contains(page, bad) {
			t.Errorf("app contains %q", bad)
		}
	}
	if !strings.Contains(page, "default-src 'none'") || !strings.Contains(page, "connect-src 'none'") {
		t.Error("app CSP is not strict")
	}
	for _, tok := range []string{"state-only", "no-stats"} {
		if got := uris(t, connect(t, srv.URL, tok)); slices.Contains(got, chartAppURI) && tok == "state-only" {
			t.Errorf("%s lists the app", tok)
		}
		if _, err := connect(t, srv.URL, tok).ReadResource(t.Context(), &mcp.ReadResourceParams{URI: chartAppURI}); err == nil {
			t.Errorf("%s reads the app", tok)
		}
	}

	env := embedSetup(t)
	etl, err := connect(t, env.url, env.mint(t, 1, 10, "c-42")).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range etl.Tools {
		if tool.Meta["ui"] != nil {
			t.Errorf("embed %s links the app", tool.Name)
		}
	}
}

// rpc posts one JSON-RPC request in the 2026-07-28 form (capabilities per request), declaring the Tasks extension.
func rpc(t *testing.T, url, tok, method string, params map[string]any) map[string]any {
	t.Helper()
	params["_meta"] = map[string]any{mcp.MetaKeyProtocolVersion: "2026-07-28",
		mcp.MetaKeyClientCapabilities: map[string]any{"extensions": map[string]any{tasksExtension: map[string]any{}}}}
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
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s: %d %s", method, resp.StatusCode, raw)
	}
	return out
}

func rpcResult(t *testing.T, msg map[string]any) map[string]any {
	t.Helper()
	r, ok := msg["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", msg)
	}
	return r
}

// blob returns the embedded file of a CallToolResult in JSON form.
func blob(t *testing.T, r map[string]any) (string, []byte) {
	t.Helper()
	content, _ := r["content"].([]any)
	for _, c := range content {
		m := c.(map[string]any)
		if m["type"] == "resource" {
			res := m["resource"].(map[string]any)
			b, err := base64.StdEncoding.DecodeString(res["blob"].(string))
			if err != nil {
				t.Fatal(err)
			}
			return res["mimeType"].(string), b
		}
	}
	t.Fatalf("no embedded file in %v", r)
	return "", nil
}

var exportArgs = map[string]any{"format": "csv", "site_ids": []int{1}, "from": "2026-03-01", "to": "2026-03-03",
	"metrics": []string{"visitors"}, "dimensions": []string{"channel"}}

// TestExportTask: a client with the Tasks extension gets a task; tasks/get returns the CSV when done; another
// credential cannot read or cancel it; tasks/cancel stops a running one; a tampered or expired id is unknown.
func TestExportTask(t *testing.T) {
	srv, _, sink := outSetup(t)
	created := rpcResult(t, rpc(t, srv.URL, "admin", "tools/call", map[string]any{"name": "export_report", "arguments": exportArgs}))
	id, _ := created["taskId"].(string)
	if created["resultType"] != "task" || created["status"] != "working" || id == "" || created["ttlMs"] != float64(exportTTL.Milliseconds()) ||
		created["pollIntervalMs"] == nil || created["createdAt"] == nil {
		t.Fatalf("create = %v", created)
	}
	var done map[string]any
	for range 100 {
		done = rpcResult(t, rpc(t, srv.URL, "admin", "tasks/get", map[string]any{"taskId": id}))
		if done["status"] != "working" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if done["status"] != "completed" || done["resultType"] != "complete" || done["taskId"] != id {
		t.Fatalf("get = %v", done)
	}
	mime, file := blob(t, done["result"].(map[string]any))
	rows, err := csv.NewReader(bytes.NewReader(file)).ReadAll()
	if err != nil || mime != "text/csv; charset=utf-8" || len(rows) != 4 || !slices.Equal(rows[0], []string{"Channel", "Visitors"}) ||
		rows[2][0] != "<script>alert(1)</script>" { // cleaned of control characters like query's cells
		t.Errorf("csv %s %q %v", mime, rows, err)
	}
	// Bound to the credential: another one of the same org and role gets not found, for get and cancel.
	for _, m := range []string{"tasks/get", "tasks/cancel"} {
		if e, _ := rpc(t, srv.URL, "other", m, map[string]any{"taskId": id})["error"].(map[string]any); e == nil ||
			!strings.Contains(e["message"].(string), "not found") {
			t.Errorf("%s by another credential: %v", m, e)
		}
	}
	if e := rpc(t, srv.URL, "admin", "tasks/get", map[string]any{"taskId": id + "x"})["error"]; e == nil {
		t.Error("tampered id accepted")
	}
	// The creating call and the finished file are each audited, and so is every tasks/get and tasks/cancel (target_type
	// mcp_task): the polls, then the refusals as denied.
	var tools, tasks []string
	for _, e := range sink.calls() {
		if e.TargetType == "mcp_task" {
			tasks = append(tasks, e.TargetID+":"+e.Outcome)
			continue
		}
		tools = append(tools, e.TargetID+":"+e.Outcome)
	}
	if !slices.Equal(tools, []string{"export_report:success", "export_report:success"}) {
		t.Errorf("audit = %v", tools)
	}
	if n := len(tasks); n < 4 || tasks[0] != "tasks/get:success" ||
		!slices.Equal(tasks[n-3:], []string{"tasks/get:denied", "tasks/cancel:denied", "tasks/get:denied"}) {
		t.Errorf("task audit = %v", tasks)
	}

	// Cancel a running export.
	slow := rpcResult(t, rpc(t, srv.URL, "admin", "tools/call", map[string]any{"name": "export_report",
		"arguments": merge(exportArgs, "metrics", []string{"slow"})}))
	sid := slow["taskId"].(string)
	if r := rpcResult(t, rpc(t, srv.URL, "admin", "tasks/cancel", map[string]any{"taskId": sid})); r["resultType"] != "complete" {
		t.Errorf("cancel = %v", r)
	}
	if r := rpcResult(t, rpc(t, srv.URL, "admin", "tasks/get", map[string]any{"taskId": sid})); r["status"] != "cancelled" {
		t.Errorf("after cancel: %v", r)
	}

	// A refused request is a tool error, no task.
	if r := rpcResult(t, rpc(t, srv.URL, "admin", "tools/call", map[string]any{"name": "export_report",
		"arguments": merge(exportArgs, "site_ids", []int{2})})); r["resultType"] == "task" || r["isError"] != true {
		t.Errorf("foreign site: %v", r)
	}
}

func TestExportHandleExpiry(t *testing.T) {
	tl := tools{confirmKey: []byte("k")}
	p := authz.Principal{OrgID: 1, Cred: authz.Credential{Type: authz.CredServiceToken, ID: 30}}
	now := time.Now()
	id := tl.signExport(exportClaims{Holder: credKey(p), Org: 1, Created: now.UnixMilli(), Args: json.RawMessage(`{}`)})
	if _, err := tl.openExport(id, p, now.Add(exportTTL-time.Minute)); err != nil {
		t.Errorf("fresh handle: %v", err)
	}
	if _, err := tl.openExport(id, p, now.Add(exportTTL+time.Minute)); err == nil {
		t.Error("expired handle accepted")
	}
	q := p
	q.OrgID = 2
	if _, err := tl.openExport(id, q, now); err == nil {
		t.Error("handle of another org accepted")
	}
	if _, err := (tools{confirmKey: []byte("other key")}).openExport(id, p, now); err == nil {
		t.Error("handle signed with another key accepted")
	}
}

// exportDone returns res, or once export_report answered working (a loaded machine is slower than exportWait), the
// result of polling get_export until the file is there (NEW-1).
func exportDone(t *testing.T, cs *mcp.ClientSession, res *mcp.CallToolResult) *mcp.CallToolResult {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		var out ExportOutput
		b, _ := json.Marshal(res.StructuredContent)
		if json.Unmarshal(b, &out) != nil || out.Status != "working" {
			return res
		}
		if time.Now().After(deadline) {
			t.Fatalf("export still working: %s", b)
		}
		var err error
		if res, err = cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_export", Arguments: map[string]any{"report_id": out.ReportID}}); err != nil || res.IsError {
			t.Fatalf("get_export: %v %+v", err, res)
		}
	}
}

// TestExportHandle: a client without the Tasks extension gets report_id; a quick file comes in the first result,
// get_export returns it again, and only to the same credential; a slow one reports working.
func TestExportHandle(t *testing.T) {
	srv, eng, _ := outSetup(t)
	cs := connect(t, srv.URL, "no-commerce")
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "export_report", Arguments: merge(exportArgs, "format", "xlsx")})
	if err != nil || res.IsError {
		t.Fatalf("export_report: %v %+v", err, res)
	}
	res = exportDone(t, cs, res)
	var out ExportOutput
	b, _ := json.Marshal(res.StructuredContent)
	if json.Unmarshal(b, &out) != nil || out.Status != "completed" || out.File == nil || out.File.Rows != 3 {
		t.Fatalf("export = %s", b)
	}
	er, ok := res.Content[1].(*mcp.EmbeddedResource)
	if !ok || er.Resource.MIMEType != exportTypes["xlsx"] {
		t.Fatalf("content = %+v", res.Content)
	}
	zr, err := zip.NewReader(bytes.NewReader(er.Resource.Blob), int64(len(er.Resource.Blob)))
	if err != nil || !slices.ContainsFunc(zr.File, func(f *zip.File) bool { return f.Name == "xl/worksheets/sheet1.xml" }) {
		t.Errorf("xlsx does not open: %v", err)
	}
	if s := eng.take(); len(s) != 1 || !slices.Equal(s[0].DeniedClasses, []string{"commerce"}) {
		t.Errorf("export scopes %+v", s)
	}
	again, text := call(t, cs, "get_export", map[string]any{"report_id": out.ReportID})
	if again.IsError || !strings.Contains(text, `"status":"completed"`) {
		t.Errorf("get_export: %s", text)
	}
	refused(t, connect(t, srv.URL, "other"), "get_export", map[string]any{"report_id": out.ReportID}, "not found")
	refused(t, cs, "get_export", map[string]any{"report_id": "exp_bogus.x"}, "not found")

	// Slow: working, with a poll interval.
	_, text = call(t, cs, "export_report", merge(exportArgs, "metrics", []string{"slow"}))
	if !strings.Contains(text, `"status":"working"`) || !strings.Contains(text, `"poll_interval_ms":1000`) {
		t.Errorf("slow export: %s", text)
	}
	// Refusals before anything runs.
	for args, want := range map[*map[string]any]string{
		ptr(merge(exportArgs, "format", "docx")):                         "format must be",
		ptr(merge(exportArgs, "metrics", []string{})):                    "metrics",
		ptr(merge(exportArgs, "compare_from", "2026-02-01")):             "one period",
		ptr(merge(exportArgs, "format", "pdf")):                          "title",
		ptr(merge(exportArgs, "format", "pdf", "site_ids", []int{1, 1})): "exactly one",
	} {
		refused(t, cs, "export_report", *args, want)
	}
	refused(t, connect(t, srv.URL, "three-days"), "export_report", merge(exportArgs, "to", "2026-03-09"), "at most 3 days")
}

func ptr[T any](v T) *T { return &v }

// TestExportPDF: the PDF report, every query of it with the caller's restrictions and aggregate data only.
func TestExportPDF(t *testing.T) {
	srv, eng, _ := outSetup(t)
	cs := connect(t, srv.URL, "no-commerce")
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "export_report", Arguments: map[string]any{"format": "pdf",
		"site_ids": []int{1}, "from": "2026-03-01", "to": "2026-03-07", "title": "March report",
		"blocks": []map[string]any{{"kind": "kpis", "metrics": []string{"visitors"}}, {"kind": "top", "metrics": []string{"visitors"}, "dimension": "channel"}}}})
	if err != nil || res.IsError {
		t.Fatalf("pdf: %v %+v", err, res)
	}
	res = exportDone(t, cs, res)
	er, ok := res.Content[1].(*mcp.EmbeddedResource)
	if !ok {
		t.Fatalf("content = %+v", res.Content)
	}
	if er.Resource.MIMEType != "application/pdf" || !bytes.HasPrefix(er.Resource.Blob, []byte("%PDF-")) ||
		!strings.HasSuffix(er.Resource.URI, "/March-report.pdf") {
		t.Errorf("pdf: %s %s %.10q", er.Resource.MIMEType, er.Resource.URI, er.Resource.Blob)
	}
	scopes := eng.take()
	if len(scopes) == 0 {
		t.Fatal("the PDF ran no query")
	}
	for _, s := range scopes {
		if !slices.Equal(s.DeniedClasses, []string{"commerce"}) || s.VisitorLevel || s.OrgID != 1 {
			t.Errorf("pdf query scope %+v", s)
		}
	}
}

// TestExportPDFGroup (OUT-2): a group's PDF shows its members' numbers, so like query it needs stats:read on every
// member; a caller who reads the group but not member 1 gets ErrGroupMemberDenied and no query runs.
func TestExportPDFGroup(t *testing.T) {
	eng := &outEngine{}
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{1: {
		{ID: 1, OrgID: 1, Name: "Site A", Timezone: "UTC"}, {ID: 3, OrgID: 1, Name: "Site C", Timezone: "UTC"},
		{ID: 9, OrgID: 1, Name: "Shops", Kind: sites.KindGroup, Timezone: "UTC"},
	}}, Engine: eng, Explore: &groupExplore{}, Auth: auth.New(outVerifier{}, nil),
		Reports: &notify.Service{Catalog: semantic.DefaultCatalog()}}))
	t.Cleanup(srv.Close)
	args := map[string]any{"format": "pdf", "site_ids": []int{9}, "from": "2026-03-01", "to": "2026-03-07", "title": "Shops",
		"blocks": []map[string]any{{"kind": "kpis", "metrics": []string{"visitors"}}}}
	refused(t, connect(t, srv.URL, "group-viewer"), "export_report", args, sites.ErrGroupMemberDenied.Error())
	if scopes := eng.take(); len(scopes) != 0 {
		t.Errorf("a refused group PDF ran %d queries", len(scopes))
	}
}

// TestExportJobCaps: a credential holds at most exportMaxPerCred files and an organization exportMaxPerOrg; a full
// cache evicts only the caller's own finished files (credential, then organization), never another tenant's.
func TestExportJobCaps(t *testing.T) {
	js := &exportJobs{m: map[string]*exportJob{}}
	now, n := time.Now(), 0
	start := func(holder string, org uint32, run func(context.Context) (*mcp.CallToolResult, ExportOutput)) (string, error) {
		n++
		id := "job" + strconv.Itoa(n)
		_, err := js.start(id, holder, org, now.Add(time.Duration(n)*time.Second), "csv", run)
		return id, err
	}
	fast := func(context.Context) (*mcp.CallToolResult, ExportOutput) {
		return &mcp.CallToolResult{}, ExportOutput{}
	}
	finished := func(holder string, org uint32) string {
		t.Helper()
		id, err := start(holder, org, fast)
		if err != nil {
			t.Fatalf("%s in org %d: %v", holder, org, err)
		}
		<-js.get(id).done
		return id
	}
	other := finished("token:90", 9) // another tenant's file, the oldest of all

	block := make(chan struct{})
	slow := func(context.Context) (*mcp.CallToolResult, ExportOutput) {
		<-block
		return &mcp.CallToolResult{}, ExportOutput{}
	}
	var mine []string
	for range exportMaxPerCred {
		id, err := start("token:1", 1, slow)
		if err != nil {
			t.Fatal(err)
		}
		mine = append(mine, id)
	}
	if _, err := start("token:1", 1, fast); err == nil || !strings.Contains(err.Error(), "4 exports in progress") {
		t.Errorf("a fifth running export of one connection: %v", err)
	}
	close(block)
	for _, id := range mine {
		<-js.get(id).done
	}
	finished("token:1", 1) // evicts the connection's oldest finished file
	if js.get(mine[0]) != nil || js.get(other) == nil {
		t.Error("a full connection evicted another file than its own oldest finished one")
	}

	for _, cred := range []string{"token:2", "token:3", "token:4"} { // org 1: 16 files
		for range exportMaxPerCred {
			finished(cred, 1)
		}
	}
	finished("token:5", 1) // evicts the org's oldest finished file
	if js.get(mine[1]) != nil || js.get(other) == nil {
		t.Error("a full organization evicted another file than its own oldest finished one")
	}

	for org := uint32(2); org <= 4; org++ { // fills the process's exportMaxJobs; the last evicts within org 4
		for c := range 4 {
			for range exportMaxPerCred {
				finished("token:"+strconv.Itoa(int(org)*10+c), org)
			}
		}
	}
	if len(js.m) != exportMaxJobs || js.get(other) == nil {
		t.Errorf("full cache: %d files, the other tenant's kept: %v", len(js.m), js.get(other) != nil)
	}
}
