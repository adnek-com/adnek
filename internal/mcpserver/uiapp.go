package mcpserver

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
)

// The interactive chart app (MCP Apps, extension io.modelcontextprotocol/ui; MCP concept §11 P4): ui://adnek/chart is
// one HTML page with its script and styles inline (ui/chart.html). A host that supports MCP Apps (Claude, VS Code)
// renders it in a sandboxed iframe next to a render_chart or query result (the tools link it in _meta.ui.resourceUri)
// and passes it the result; its Refresh runs query again through the host's MCP session, so every call carries the
// user's own token and goes through the same checks as any other call. The page loads nothing: its CSP allows only its
// own inline script and style (by hash), no network, and it sets every value from the server as text, never as markup.
// It is listed and readable only for callers who may use render_chart (filterResources, readApp); /mcp/embed does not
// serve it.

const (
	chartAppURI  = "ui://adnek/chart"
	chartAppMIME = "text/html;profile=mcp-app"
)

//go:embed ui/chart.html
var chartAppSource string

// chartAppHTML is the page with the hashes of its inline script and style in its CSP.
var chartAppHTML = withCSPHashes(chartAppSource)

func withCSPHashes(page string) string {
	hash := func(tag string) string {
		_, rest, _ := strings.Cut(page, "<"+tag+">")
		body, _, _ := strings.Cut(rest, "</"+tag+">")
		sum := sha256.Sum256([]byte(body))
		return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
	}
	return strings.NewReplacer("{{script-hash}}", hash("script"), "{{style-hash}}", hash("style")).Replace(page)
}

// appMeta is the _meta of the app resource: no domain beyond the page itself, a border around it.
func appMeta() mcp.Meta {
	return mcp.Meta{"ui": map[string]any{
		"csp":           map[string]any{"connectDomains": []string{}, "resourceDomains": []string{}},
		"prefersBorder": true,
	}}
}

// toolAppMeta links the chart app from a tool (the deprecated flat key too, for hosts of the first Apps drafts).
func toolAppMeta() mcp.Meta {
	return mcp.Meta{"ui": map[string]any{"resourceUri": chartAppURI}, "ui/resourceUri": chartAppURI}
}

// addApps registers the chart app when render_chart is offered.
func (t tools) addApps(srv *mcp.Server) {
	srv.AddResource(&mcp.Resource{URI: chartAppURI, Name: "chart_app", Title: "Interactive chart", MIMEType: chartAppMIME,
		Description: "Interactive chart and table view of render_chart and query results, for hosts that support MCP Apps.",
		Meta:        appMeta()}, t.readApp)
}

// readApp serves the chart app to callers who may use render_chart (its permission, data class, toolset), audited like
// a resource read.
func (t tools) readApp(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	call := &mcp.CallToolRequest{Session: req.Session, Extra: req.Extra, Params: &mcp.CallToolParamsRaw{Name: "render_chart"}}
	p, err := principal(call)
	if err != nil {
		return nil, err
	}
	start, s := time.Now(), specs["render_chart"]
	if err = offered(p, s); err == nil {
		err = t.permitted(ctx, p, authz.StatsRead)
	}
	outcome := audit.Success
	if err != nil {
		outcome = audit.Denied
	}
	t.resourceRead(ctx, req.Extra.TokenInfo, chartAppURI, s.Name, nil, outcome, 0, time.Since(start))
	if err != nil {
		return nil, err
	}
	return &mcp.ReadResourceResult{Cacheable: mcp.Cacheable{TTLMs: int(time.Hour.Milliseconds()), CacheScope: "private"},
		Contents: []*mcp.ResourceContents{{URI: chartAppURI, MIMEType: chartAppMIME, Text: chartAppHTML, Meta: appMeta()}}}, nil
}
