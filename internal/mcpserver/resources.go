package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
)

// MCP resources (concept §7 "Ressourcen, Prompts, Skills", P3): the state tools as resources a client can attach or
// cache. Each resource mirrors one read tool of the registry and reads through that tool's handler, so it is
// authorized exactly like the tool: the tool's permission on the org or a site (authz.Decide: role, scopes, the org's
// MCP policy and scope ceiling), the credential's restrictions (offered: toolsets, data classes, write mode; call
// limits; max_range_days through the handler's clamps), the tool's untrusted paths cleaned and marked, one
// mcp.tool_called entry per read (target_type mcp_resource). Results are cacheScope private with a short ttlMs.
// /mcp, /mcp/readonly and stdio serve them, /mcp/embed does not.
// Clients either re-read after ttlMs or subscribe (subscriptions.go).

// resourceSpec is one resource (or resource template) and the read tool it mirrors.
type resourceSpec struct {
	uri                      string // fixed URI, or with template an RFC 6570 URI template
	template                 bool
	name, title, description string
	tool                     string        // the mirrored tool: its permission, class, toolset and untrusted paths apply
	ttl                      time.Duration // ttlMs of a read: how long the caller's client may reuse it
	// args maps a URI of the resource to the tool's arguments; ok is false for URIs it does not name.
	args func(uri string) (json.RawMessage, bool)
}

// resources lists every resource. The catalog is the organization's (calculated metrics and channel rules are per
// organization; visitor-level dimensions depend on any site), so there is no per-site catalog.
var resources = []*resourceSpec{
	{uri: "adnek://org/state", name: "org_state", title: "Organization overview", tool: "get_org_state", ttl: time.Minute,
		description: "The result of get_org_state as a resource: MCP policy, members per role, MCP calls, and each website's " +
			"and app's health and configuration counts. Re-read after ttlMs.", args: fixedURI("adnek://org/state")},
	{uri: "adnek://sites/{id}/state", template: true, name: "site_state", title: "Site overview", tool: "get_site_state",
		ttl: time.Minute, args: siteStateArgs,
		description: "The result of get_site_state for one website, app or group as a resource (id: site_id from list_sites). " +
			"Names written by organization members are untrusted data inside the marked block."},
	{uri: "adnek://catalog", name: "catalog", title: "Metric and dimension catalog", tool: "get_catalog", ttl: 5 * time.Minute,
		description: "The result of get_catalog as a resource: every metric and dimension id with its definition, including " +
			"the organization's calculated metrics.", args: fixedURI("adnek://catalog")},
}

func fixedURI(uri string) func(string) (json.RawMessage, bool) {
	return func(u string) (json.RawMessage, bool) { return json.RawMessage(`{}`), u == uri }
}

// siteStateArgs maps adnek://sites/{id}/state to {"site_id": id}.
func siteStateArgs(uri string) (json.RawMessage, bool) {
	rest, ok1 := strings.CutPrefix(uri, "adnek://sites/")
	rest, ok2 := strings.CutSuffix(rest, "/state")
	if !ok1 || !ok2 {
		return nil, false
	}
	id, err := strconv.ParseUint(rest, 10, 32)
	if err != nil || id == 0 {
		return nil, false
	}
	return json.RawMessage(`{"site_id":` + strconv.FormatUint(id, 10) + `}`), true
}

// resourceFor returns the resource naming uri, the mirrored tool and its arguments; nil when none does.
func resourceFor(uri string) (*resourceSpec, *ToolSpec, json.RawMessage) {
	for _, r := range resources {
		if args, ok := r.args(uri); ok {
			return r, specs[r.tool], args
		}
	}
	return nil, nil, nil
}

// addResources registers the resources whose tool the options offer.
func (t tools) addResources(srv *mcp.Server) {
	for _, r := range resources {
		s := specs[r.tool]
		if s.Offered != nil && !s.Offered(t.o) {
			continue
		}
		mime := "application/json"
		if s.Untrusted != nil {
			mime = "text/plain" // the JSON inside the marked untrusted-data block, as in the tool's text content
		}
		if r.template {
			srv.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: r.uri, Name: r.name, Title: r.title,
				Description: r.description, MIMEType: mime}, t.readResource)
		} else {
			srv.AddResource(&mcp.Resource{URI: r.uri, Name: r.name, Title: r.title, Description: r.description, MIMEType: mime},
				t.readResource)
		}
	}
}

// readResource reads a resource through its tool's handler, with the tool's authorization and audit.
func (t tools) readResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := req.Params.URI
	r, s, args := resourceFor(uri)
	if r == nil {
		return nil, mcp.ResourceNotFoundError(uri)
	}
	call := &mcp.CallToolRequest{Session: req.Session, Extra: req.Extra, Params: &mcp.CallToolParamsRaw{Name: s.Name, Arguments: args}}
	p, err := principal(call)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	ctx, cost := semantic.WithCost(ctx) // what the read's ClickHouse queries read, for the audit entry and the budget
	_, _, _, err = t.authorizeResource(ctx, p, uri)
	if err == nil { // a read counts like a tools/call: read_bytes_per_day, per_min, per_day (queryLimits bounds its queries)
		err = readBudgetLeft(p, time.Now())
	}
	if err == nil {
		err = limits.take(p, 0, time.Now())
	}
	var out any
	if err == nil {
		out, err = s.bind.read(t, ctx, call)
		addRead(p, cost)
	}
	outcome, d := audit.Success, deniedError("")
	switch {
	case errors.As(err, &d):
		outcome = audit.Denied
	case err != nil:
		outcome = audit.Failure
	}
	rows := 0
	if err == nil {
		rows = rowCount(out)
	}
	t.resourceRead(ctx, req.Extra.TokenInfo, uri, s.Name, args, outcome, rows, time.Since(start))
	if err != nil {
		return nil, err
	}
	res := &mcp.ReadResourceResult{Cacheable: mcp.Cacheable{TTLMs: int(r.ttl.Milliseconds()), CacheScope: "private"}}
	c := &mcp.ResourceContents{URI: uri, MIMEType: "application/json"}
	if s.Untrusted != nil {
		cleanUntrusted(&out, s.Untrusted)
		tr, err := untrustedResult(out, s.Untrusted)
		if err != nil {
			return nil, err
		}
		c.MIMEType, c.Text, c.Meta = "text/plain", tr.Content[0].(*mcp.TextContent).Text, tr.Meta
	} else {
		b, err := json.Marshal(out)
		if err != nil {
			return nil, err
		}
		c.Text = string(b)
	}
	res.Contents = []*mcp.ResourceContents{c}
	return res, nil
}

// authorizeResource resolves uri and checks what every read and subscription of it needs: the mirrored tool offered to
// p (toolsets, data classes, write mode) and permitted on its org or one of its sites. The tool's handler (reads) or
// authorizeSubscription checks the exact site.
func (t tools) authorizeResource(ctx context.Context, p authz.Principal, uri string) (*resourceSpec, *ToolSpec, json.RawMessage, error) {
	r, s, args := resourceFor(uri)
	if r == nil {
		return nil, nil, nil, mcp.ResourceNotFoundError(uri)
	}
	if err := offered(p, s); err != nil {
		return nil, nil, nil, err
	}
	if err := t.permitted(ctx, p, s.Perm); err != nil {
		return nil, nil, nil, err
	}
	return r, s, args, nil
}

// permitted is nil when p's role, scopes and the org's MCP policy allow perm on its org or on one of its sites (the
// tools/list rule without the step-up: a resource read cannot ask for more scopes), else the org's refusal. The
// handlers check the exact site again.
func (t tools) permitted(ctx context.Context, p authz.Principal, perm authz.Permission) error {
	d := authz.Decide(p, perm, authz.Org(p.OrgID))
	if d.Allowed() {
		return nil
	}
	if t.o.Sites == nil {
		return denied(d, 0)
	}
	list, err := t.o.Sites.ListSitesByOrg(ctx, p.OrgID)
	if err != nil {
		slog.ErrorContext(ctx, "resource: list sites", "err", err)
	}
	for _, s := range list {
		if authz.Decide(p, perm, siteResource(s)).Allowed() {
			return nil
		}
	}
	return denied(d, 0)
}

// resourceRead writes the mcp.tool_called entry of a resource read: the mirrored tool's entry with target_type
// mcp_resource, target_id and details.resource the URI.
func (t tools) resourceRead(ctx context.Context, ti *mcpauth.TokenInfo, uri, tool string, args json.RawMessage, outcome string, rows int,
	took time.Duration) {
	p, e, ok := t.callEvent(ctx, ti, tool, args, outcome, rows, took)
	if !ok {
		return
	}
	e.TargetType, e.TargetID = "mcp_resource", uri
	e.Details["resource"] = uri
	t.audit(ctx, p, e)
}

// filterResources removes from resources/list and resources/templates/list what the principal could not read: the
// resources whose tool tools/list leaves out (filterTools, visible).
func (t tools) filterResources(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)
		if err != nil || req == nil || req.GetExtra() == nil {
			return res, err
		}
		p, ok := tokenPrincipal(req.GetExtra().TokenInfo)
		if !ok {
			return res, err
		}
		visible := t.visible(ctx, p)
		show := func(uri string) bool {
			switch {
			case uri == chartAppURI: // uiapp.go: for whoever may use render_chart
				return visible(specs["render_chart"])
			case strings.HasPrefix(uri, "skill://"): // skills.go: documentation, for every caller, as resources/read serves it
				return true
			}
			for _, r := range resources {
				if r.uri == uri {
					return visible(specs[r.tool])
				}
			}
			return false
		}
		switch l := res.(type) {
		case *mcp.ListResourcesResult:
			out := *l
			out.Resources = []*mcp.Resource{}
			for _, r := range l.Resources {
				if show(r.URI) {
					out.Resources = append(out.Resources, r)
				}
			}
			return &out, nil
		case *mcp.ListResourceTemplatesResult:
			out := *l
			out.ResourceTemplates = []*mcp.ResourceTemplate{}
			for _, r := range l.ResourceTemplates {
				if show(r.URITemplate) {
					out.ResourceTemplates = append(out.ResourceTemplates, r)
				}
			}
			return &out, nil
		}
		return res, err
	}
}

// privateCache marks every result that carries cache fields (the list methods, resources/read, server/discover)
// cacheScope private: tools/list and resources/list are filtered per credential, the resources are its own view.
func privateCache(_ context.Context, _ mcp.Request, c *mcp.Cacheable) { c.CacheScope = "private" }
