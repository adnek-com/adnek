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
	if f := p.Cred.Restrictions.RowFilter; f != nil { // embed tokens (embed.go): whatever the surface
		s.RowFilter = &semantic.RowFilter{Dimension: f.Dimension, Value: f.Value}
	}
	return s
}

// offered reports why tool s is not available to p under its restrictions; nil when it is. tools/list leaves such
// tools out and tools/call refuses them. get_access is in every toolset: it shows only the caller's own access.
func offered(p authz.Principal, s *ToolSpec) error {
	r := p.Cred.Restrictions
	switch {
	case len(r.Toolsets) > 0 && s.Name != "get_access" && !slices.Contains(r.Toolsets, string(s.Toolset)) &&
		// apply_config_plan plans tracking changes too (each step is checked on its own: planConfig)
		!(s.Name == "apply_config_plan" && slices.Contains(r.Toolsets, string(ToolsetTracking))):
		return deniedError(fmt.Sprintf("%s belongs to the toolset %s, which this connection does not include (toolsets %v)", s.Name, s.Toolset, r.Toolsets))
	case slices.Contains(p.DeniedClasses(p.OrgID), string(s.Class)):
		return deniedError(fmt.Sprintf("%s reads %s data, which this organization or connection does not allow over MCP; %s", s.Name, s.Class, policyHint))
	case s.write() && r.Mode() == authz.WriteRead:
		return deniedError(s.Name + " changes data, and this connection is read-only")
	}
	return nil
}

// max_range_days (authz.Restrictions.MaxRangeDays) bounds the window a call asks for: from..to and, separately,
// compare_from..compare_to (checkPeriod, every tool; semantic.Scope.MaxRangeDays checks the analyses again). Days
// before the window whose data the result shows count with it: attribution's lookback_days, journeys' window_days
// (checkWindow), retention's follow-up periods (semantic.Engine.Retention). Baselines that only feed aggregates do not
// count: get_anomalies' weeks before each day, get_forecast's history (exemptBaseline). Fixed windows without a
// period argument (verify_install, the health counts of the state tools) are clamped to the limit (clampSince).

// checkPeriod holds a call's period arguments (from/to, compare_from/compare_to) to the credential's max_range_days,
// for every tool.
func checkPeriod(p authz.Principal, args json.RawMessage) error {
	var a struct {
		From        string `json:"from"`
		To          string `json:"to"`
		CompareFrom string `json:"compare_from"`
		CompareTo   string `json:"compare_to"`
	}
	_ = json.Unmarshal(args, &a) // invalid arguments fail in the tool
	if err := checkWindow(p, a.From, a.To, 0, ""); err != nil {
		return err
	}
	return checkWindow(p, a.CompareFrom, a.CompareTo, 0, "")
}

// checkWindow refuses the period from..to (days YYYY-MM-DD) when it plus extra days before it, which the result shows
// too (what names them), exceeds p's max_range_days. A missing to counts as today, the latest default of any tool;
// today is the latest calendar day anywhere (UTC+14), so no site timezone defaults to a later one. A missing from and
// malformed days are left to the tool, which checks the period it defaults to again
// (semantic.Scope.MaxRangeDays, or checkWindow after defaulting: list_visits, list_error_groups).
func checkWindow(p authz.Principal, from, to string, extra int, what string) error {
	maxDays := p.Cred.Restrictions.MaxRangeDays
	if to == "" && from != "" {
		to = time.Now().UTC().Add(14 * time.Hour).Format(time.DateOnly)
	}
	f, err1 := time.Parse(time.DateOnly, from)
	t, err2 := time.Parse(time.DateOnly, to)
	if maxDays == 0 || err1 != nil || err2 != nil {
		return nil
	}
	days := int(t.Sub(f).Hours()/24) + 1
	switch {
	case days > maxDays:
		return deniedError(fmt.Sprintf("the period %s to %s has %d days; this connection may query at most %d days at a time", from, to, days, maxDays))
	case days+extra > maxDays:
		return deniedError(fmt.Sprintf("the period %s to %s with %s (%d days before it) covers %d days; this connection may query at most %d days at a time",
			from, to, what, extra, days+extra, maxDays))
	}
	return nil
}

// exemptBaseline widens scope's longest period by the baseline days a tool reads before the window the caller asked
// for (checked by checkPeriod): the baseline only feeds aggregates.
func exemptBaseline(scope semantic.Scope, days int) semantic.Scope {
	if scope.MaxRangeDays > 0 {
		scope.MaxRangeDays += days
	}
	return scope
}

// clampSince moves since forward so that since..today (UTC days, as the hourly queries read) stays within p's
// max_range_days; clamped reports whether it moved.
func clampSince(p authz.Principal, since, now time.Time) (time.Time, bool) {
	maxDays := p.Cred.Restrictions.MaxRangeDays
	first := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, 1-maxDays) // the first day of the last maxDays days
	if maxDays == 0 || !since.Before(first) {
		return since, false
	}
	return first, true
}

// callLimits applies the credentials' request budgets (authz.Limits): one iam.Limiter per budget (per_min, per_day,
// writes_per_hour), keyed by the credential, the credential's limit passed per call (iam.Limiter.Take), so a changed
// limit keeps the calls already counted; with Valkey configured the replicas share the counts (iam.ShareLimits), else
// each process counts its own.
// ponytail: without Valkey every process has its own count, so N replicas allow up to N times a budget; configure
// Valkey (ADNEK_VALKEY_URL) for multi-instance deployments that rely on these limits.
type callLimits struct {
	mu   sync.Mutex
	byID map[string]*iam.Limiter
}

// limits is shared by /mcp, /mcp/readonly and stdio: one budget per credential, whichever endpoint it uses; across
// processes (replicas, every `adnek mcp --stdio` session) through Valkey (iam.ShareLimits in serve and RunMCPStdio).
var limits = &callLimits{byID: map[string]*iam.Limiter{}}

func (c *callLimits) limiter(name string, window time.Duration) *iam.Limiter {
	id := "mcp_" + name
	c.mu.Lock()
	defer c.mu.Unlock()
	l := c.byID[id]
	if l == nil {
		l = iam.NewLimiter(id, 0, window)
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

// budgets are p's call limits (those set) and the key its calls are counted under. An embed token's key is its minting
// service token's (Cred.ID is the minter's): they share the read budget.
func budgets(p authz.Principal) (key string, out []budget) {
	l := p.Cred.Restrictions.Limits
	kind := "token" // service and personal tokens, and embed tokens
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
		out = append(out, CallUsage{Limit: b.name, Max: b.n, Used: c.limiter(b.name, b.window).Count(key, now)})
	}
	if n := p.Cred.Restrictions.Limits.ReadBytesPerDay; n > 0 {
		used, _ := readBytes.Used(key, now)
		out = append(out, CallUsage{Limit: "read_bytes_per_day", Max: int(n), Used: int(used)})
	}
	return out
}

// take counts against p's credential limits: with writes 0 one call (per_min, per_day; restrictCalls, every tools/call),
// else that many changes (writes_per_hour; the write machinery, once changes run or wait for an approval). It refuses
// when a limit is used up; what it already counted is given back then.
func (c *callLimits) take(p authz.Principal, writes int, now time.Time) error {
	key, bs := budgets(p)
	var taken []*iam.Limiter
	for _, b := range bs {
		if b.write != (writes > 0) {
			continue
		}
		lim := c.limiter(b.name, b.window)
		for range max(writes, 1) {
			if retry, ok := lim.Take(key, b.n, now); !ok {
				for _, l := range taken {
					l.Give(key, now)
				}
				return deniedError(fmt.Sprintf("this connection's limit of %d %s is used up; retry in %s", b.n, b.what, retry.Round(time.Second)))
			}
			taken = append(taken, lim)
		}
	}
	return nil
}

// readBytes is the cost budget read_bytes_per_day (authz.Limits.ReadBytesPerDay): the bytes the ClickHouse queries of a
// credential's tool calls, resource reads and exports read (semantic.Cost), keyed like the call limits and added after
// each (addRead). Embed tokens carry their minting token's budget under its key (iam.EmbedAuth.Verify), so all its
// chat sessions share it. A call is refused once the budget is used up; every call already running when it runs out
// finishes, so it can be exceeded by what the calls in flight then read, each of their queries at most
// ADNEK_MCP_MAX_BYTES_PER_QUERY (queryLimits).
var readBytes = iam.NewBudget("mcp_read_bytes_per_day", 24*time.Hour)

// addRead adds what cost read to p's read_bytes_per_day; nothing without that budget.
func addRead(p authz.Principal, cost *semantic.Cost) {
	if p.Cred.Restrictions.Limits.ReadBytesPerDay == 0 {
		return
	}
	_, read := cost.Read()
	key, _ := budgets(p)
	readBytes.Add(key, int64(read), time.Now()) //nolint:gosec // G115: bytes one call read, far below MaxInt64; failed calls count too
}

// readBudgetLeft refuses a call of p once p's read_bytes_per_day is used up.
func readBudgetLeft(p authz.Principal, now time.Time) error {
	n := p.Cred.Restrictions.Limits.ReadBytesPerDay
	if n == 0 {
		return nil
	}
	key, _ := budgets(p)
	if used, left := readBytes.Used(key, now); used >= n {
		return deniedError(fmt.Sprintf("this connection's budget of %s read per day is used up (%s read); retry in %s",
			semantic.Bytes(n), semantic.Bytes(used), left.Round(time.Second)))
	}
	return nil
}

// callTimeout bounds a whole tools/call or resources/read, whatever number of queries it runs (get_digest, the state
// tools, insights): an abandoned call frees its org's query slots (querylimit). Exports run as jobs of their own
// (exportTimeout). ponytail: one fixed value; make it a setting if real calls need longer.
const callTimeout = 3 * time.Minute

// queryLimits bounds each ClickHouse query of a tools/call and a resources/read (semantic.WithQueryLimits:
// ADNEK_MCP_MAX_BYTES_PER_QUERY, ADNEK_MCP_QUERY_TIMEOUT) and the call as a whole (callTimeout), for /mcp,
// /mcp/readonly, /mcp/embed and stdio.
func (t tools) queryLimits(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method == "tools/call" || method == "resources/read" {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, callTimeout)
			defer cancel()
			ctx = semantic.WithQueryLimits(ctx, t.o.MaxQueryBytes, t.o.QueryTimeout)
		}
		return next(ctx, method, req)
	}
}

// usableTool is nil when tools/list shows s to p (visible: restrictions, role and MCP policy on the org or a site; a
// missing scope still counts, the handler or the OAuth step-up says so), else the refusal of a call of s. So a call
// never reaches further than the listing, whatever the handler checks itself.
func (t tools) usableTool(ctx context.Context, p authz.Principal, s *ToolSpec) error {
	if err := offered(p, s); err != nil {
		return err
	}
	if t.visible(ctx, p)(s) {
		return nil
	}
	// The refusal names the org's MCP policy when a site's decision does (visits:read is decided on a site's visitor log).
	perm := s.perms()[0]
	d := authz.Decide(p, perm, authz.Org(p.OrgID))
	if d.Reason != authz.ReasonPolicy && t.o.Sites != nil {
		list, _ := t.o.Sites.ListSitesByOrg(authz.WithPrincipal(ctx, p), p.OrgID) // a failure is logged by visible
		for _, site := range list {
			if sd := authz.Decide(p, perm, siteResource(site)); sd.Reason == authz.ReasonPolicy {
				d = sd
				break
			}
		}
	}
	if d.Outcome == authz.Forbidden {
		return denied(d, 0)
	}
	return deniedError(fmt.Sprintf("not allowed: %s needs %s on this organization or one of its websites and apps", s.Name, perm))
}

// restrictCalls refuses a tools/call that p's restrictions rule out (offered, checkPeriod, limits) or that tools/list
// does not show p (usableTool) with a tool error the model can act on; auditCalls, which runs before it, logs it as
// denied.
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
		err := t.usableTool(ctx, p, s)
		if err == nil {
			err = checkPeriod(p, call.Params.Arguments)
		}
		if err == nil && s.Name != "get_access" { // get_access reads no ClickHouse and tells why calls are refused
			err = readBudgetLeft(p, time.Now()) // before take: a refused call counts against no limit
		}
		if err == nil {
			err = limits.take(p, 0, time.Now()) // writes_per_hour: when a change runs or is filed (writes.go)
		}
		if err != nil {
			noteCall(ctx, nil, err)
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
		}
		if p.Cred.Restrictions.Limits.ReadBytesPerDay == 0 {
			return next(ctx, method, req)
		}
		cost := semantic.CostOf(ctx) // auditCalls' when the server audits
		if cost == nil {
			ctx, cost = semantic.WithCost(ctx)
		}
		res, err := next(ctx, method, req)
		addRead(p, cost)
		return res, err
	}
}

// checkFilters refuses filters on fields of a class p may not read over MCP (semantic.Catalog.CheckClasses), for the
// tools whose analyses take filters without a semantic.Scope (visits log, recordings, error groups).
func (t tools) checkFilters(p authz.Principal, orgID uint32, filters []semantic.Filter) error {
	return t.o.Catalog.CheckClasses(restrict(p, semantic.Scope{OrgID: orgID}), semantic.Query{Filters: filters})
}
