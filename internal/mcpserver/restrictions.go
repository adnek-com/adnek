package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/semantic"
)

// Restrictions over MCP (concept §6.3, §6.4): the org's mcp_deny_classes and the credential's authz.Restrictions narrow
// what a principal may do on top of role, scopes and the MCP scope ceiling (authz.Decide). They are enforced here per
// tool (tools/list and tools/call: toolsets, data class, write mode, period, limits) and in the semantic layer per
// metric and dimension (restrict: semantic.Scope.DeniedClasses and MaxRangeDays).

// ReadOnlyHandler is /mcp/readonly (concept §4.1): the same audience and credentials as /mcp, but every credential
// gets write_mode read, so only read tools (readOnlyHint) are listed and callable, whatever else it allows.
func ReadOnlyHandler(o Options) http.Handler { return handler(o, true) }

// restrict adds p's MCP restrictions to a scope built for p: the denied data classes (org and credential) and the
// credential's longest period.
func restrict(p authz.Principal, s semantic.Scope) semantic.Scope {
	s.DeniedClasses = p.DeniedClasses(s.OrgID)
	if p.Via == authz.ViaMCP {
		s.MaxRangeDays = p.Cred.Restrictions.MaxRangeDays
	}
	return s
}

// offered reports why tool s is not available to p under its restrictions; nil when it is. tools/list leaves such
// tools out and tools/call refuses them.
func offered(p authz.Principal, s *ToolSpec) error {
	r := p.Cred.Restrictions
	switch {
	case len(r.Toolsets) > 0 && !slices.Contains(r.Toolsets, string(s.Toolset)):
		return deniedError(fmt.Sprintf("%s belongs to the toolset %s, which this connection does not include (toolsets %v)", s.Name, s.Toolset, r.Toolsets))
	case slices.Contains(p.DeniedClasses(p.OrgID), string(s.Class)):
		return deniedError(fmt.Sprintf("%s reads %s data, which this organization or connection does not allow over MCP; %s", s.Name, s.Class, policyHint))
	case s.write() && r.Mode() == authz.WriteRead:
		return deniedError(s.Name + " changes data, and this connection is read-only")
	}
	return nil
}

// checkPeriod holds a call's period arguments (from/to, compare_from/compare_to) to the credential's max_range_days,
// for every tool; semantic.Scope.MaxRangeDays checks the analyses again.
func checkPeriod(p authz.Principal, args json.RawMessage) error {
	maxDays := p.Cred.Restrictions.MaxRangeDays
	if maxDays == 0 {
		return nil
	}
	var a struct {
		From        string `json:"from"`
		To          string `json:"to"`
		CompareFrom string `json:"compare_from"`
		CompareTo   string `json:"compare_to"`
	}
	_ = json.Unmarshal(args, &a) // invalid arguments fail in the tool
	for _, r := range [][2]string{{a.From, a.To}, {a.CompareFrom, a.CompareTo}} {
		from, err1 := time.Parse(time.DateOnly, r[0])
		to, err2 := time.Parse(time.DateOnly, r[1])
		if err1 != nil || err2 != nil { // missing or malformed: the tool reports it
			continue
		}
		if days := int(to.Sub(from).Hours()/24) + 1; days > maxDays {
			return deniedError(fmt.Sprintf("the period %s to %s has %d days; this connection may query at most %d days at a time", r[0], r[1], days, maxDays))
		}
	}
	return nil
}

// callLimits applies the credentials' request budgets (authz.Limits). Limits differ per credential, so there is one
// iam.Limiter per window and limit value, keyed by the credential; with Valkey configured the replicas share the counts
// (iam.ShareLimits), else each process counts its own.
// ponytail: without Valkey every process has its own count, so N replicas allow up to N times a budget; configure
// Valkey (ADNEK_VALKEY_URL) for multi-instance deployments that rely on these limits.
type callLimits struct {
	mu   sync.Mutex
	byID map[string]*iam.Limiter
}

// limits is shared by /mcp, /mcp/readonly and stdio: one budget per credential, whichever endpoint it uses.
var limits = &callLimits{byID: map[string]*iam.Limiter{}}

func (c *callLimits) limiter(name string, n int, window time.Duration) *iam.Limiter {
	id := "mcp_" + name + "_" + strconv.Itoa(n)
	c.mu.Lock()
	defer c.mu.Unlock()
	l := c.byID[id]
	if l == nil {
		l = iam.NewLimiter(id, n, window)
		c.byID[id] = l
	}
	return l
}

type budget struct {
	name, what string
	n          int
	window     time.Duration
	write      bool // counts write tools only
}

// budgets are p's call limits (those set) and the key its calls are counted under.
func budgets(p authz.Principal) (key string, out []budget) {
	l := p.Cred.Restrictions.Limits
	kind := "token"
	if p.Cred.Type == authz.CredOAuth {
		kind = "oauth"
	}
	for _, b := range []budget{{"per_min", "calls per minute", l.PerMin, time.Minute, false},
		{"per_day", "calls per day", l.PerDay, 24 * time.Hour, false}, {"writes_per_hour", "changes per hour", l.WritesPerHour, time.Hour, true}} {
		if b.n > 0 {
			out = append(out, b)
		}
	}
	return kind + ":" + strconv.FormatInt(p.Cred.ID, 10), out
}

// usage is p's call limits with the calls counted in their current windows (get_access).
func (c *callLimits) usage(p authz.Principal, now time.Time) []CallUsage {
	key, bs := budgets(p)
	out := []CallUsage{}
	for _, b := range bs {
		out = append(out, CallUsage{Limit: b.name, Max: b.n, Used: c.limiter(b.name, b.n, b.window).Count(key, now)})
	}
	return out
}

// take counts one call of p (a write if write) against its credential's limits, or refuses it when one is used up.
func (c *callLimits) take(p authz.Principal, write bool, now time.Time) error {
	key, bs := budgets(p)
	var take []*iam.Limiter
	for _, b := range bs {
		if b.write && !write {
			continue
		}
		lim := c.limiter(b.name, b.n, b.window)
		if retry, blocked := lim.Blocked(key, now); blocked {
			return deniedError(fmt.Sprintf("this connection's limit of %d %s is used up; retry in %s", b.n, b.what, retry.Round(time.Second)))
		}
		take = append(take, lim)
	}
	for _, lim := range take {
		lim.Add(key, now)
	}
	return nil
}

// restrictCalls refuses a tools/call that p's restrictions rule out (offered, checkPeriod, limits) with a tool error
// the model can act on; auditCalls, which runs before it, logs it as denied.
func (t tools) restrictCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if method != "tools/call" || !ok || call.Params == nil || req.GetExtra() == nil {
			return next(ctx, method, req)
		}
		p, ok := tokenPrincipal(req.GetExtra().TokenInfo)
		s := specs[call.Params.Name]
		if !ok || s == nil { // the SDK answers unknown tools
			return next(ctx, method, req)
		}
		err := offered(p, s)
		if err == nil {
			err = checkPeriod(p, call.Params.Arguments)
		}
		if err == nil {
			err = limits.take(p, s.write(), time.Now())
		}
		if err != nil {
			noteCall(ctx, nil, err)
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
		}
		return next(ctx, method, req)
	}
}
