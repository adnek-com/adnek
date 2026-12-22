package mcpserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

// The mcp.tool_called audit entry (concept §6.8): one per tools/call, reads included, written by auditCalls (and by
// scopeGate for calls it refuses). It is one synchronous INSERT through the existing audit writer, like every other
// audit event: no batching or sampling, so no call goes unlogged; a failed write is logged and never fails the call.
// The entry is small (no result data, arguments only as a keyed hash except the redacted arguments of write tools).
// Its cost, read_rows and read_bytes, sums the ClickHouse progress of the semantic engine's queries of the call
// (semantic.WithCost); reads outside the engine (the cached activity of the state tools, Postgres) count 0.

// ToolCalledAction is the audit action of every MCP tool call.
const ToolCalledAction = "mcp.tool_called"

// clientKey is the TokenInfo.Extra key carrying the caller's iam.Client (address, user agent family) over HTTP.
const clientKey = "adnek.client"

type callKey struct{}

type clientCtxKey struct{}

// withClient puts the caller's iam.Client of ti (HTTP only) on ctx for its audit entries.
func withClient(ctx context.Context, ti *mcpauth.TokenInfo) context.Context {
	if ti != nil {
		if c, ok := ti.Extra[clientKey].(iam.Client); ok {
			return context.WithValue(ctx, clientCtxKey{}, c)
		}
	}
	return ctx
}

// callNote is what the tool handler reports to auditCalls through the context.
type callNote struct {
	rows   int
	denied bool
	failed bool // a result that reports a failure without a tool error: a plan that stopped part-way
}

// deniedError is a tool error that refuses access (role, scope, site, policy): outcome denied in the audit.
type deniedError string

func (e deniedError) Error() string { return string(e) }

// toolError maps the error of an analysis (what, e.g. "funnel") to the tool error every read tool returns: invalid
// queries and a busy org pass with their message, which tells the model what to fix; a visitor-level refusal is
// denied (as REST's 403); a timeout says so; anything else is logged and hidden.
func toolError(ctx context.Context, what string, err error) error {
	switch {
	case errors.Is(err, semantic.ErrVisitorLevel):
		return deniedError(err.Error())
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("query timed out; narrow the date range or add filters")
	}
	slog.ErrorContext(ctx, what, "err", err)
	return errors.New(what + " failed")
}

// noteCall records a handler's outcome for auditCalls.
func noteCall(ctx context.Context, out any, err error) {
	n, _ := ctx.Value(callKey{}).(*callNote)
	if n == nil {
		return
	}
	var d deniedError
	n.denied = errors.As(err, &d)
	if err == nil {
		n.rows = rowCount(out)
	}
	if w, ok := out.(WriteResult); ok && w.Status == "failed" {
		n.failed = true
	}
}

// rowCount is the size of a result: its Rows, else its longest top-level list; 1 for a single object.
func rowCount(v any) int {
	rv := reflect.Indirect(reflect.ValueOf(v))
	switch rv.Kind() {
	case reflect.Slice:
		return rv.Len()
	case reflect.Struct:
		if f := rv.FieldByName("Rows"); f.IsValid() && f.Kind() == reflect.Slice {
			return f.Len()
		}
		n, lists := 0, false
		for i := range rv.NumField() {
			if f := rv.Field(i); f.Kind() == reflect.Slice {
				n, lists = max(n, f.Len()), true
			}
		}
		if !lists {
			return 1
		}
		return n
	}
	return 0
}

// auditCalls writes the mcp.tool_called entry of every tools/call, and of every tasks/get and tasks/cancel (the
// export_report task: target_type mcp_task, target_id the method).
func (t tools) auditCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, isCall := req.(*mcp.CallToolRequest)
		task, isTask := req.(*mcp.ServerRequest[*taskParams])
		switch {
		case t.o.Audit == nil:
			return next(ctx, method, req)
		case method == "tools/call" && isCall && call.Params != nil:
		case (method == "tasks/get" || method == "tasks/cancel") && isTask && task.Params != nil:
		default:
			return next(ctx, method, req)
		}
		note := &callNote{}
		start := time.Now()
		ctx, _ = semantic.WithCost(ctx) // what the call's ClickHouse queries read, for toolCalled
		res, err := next(context.WithValue(ctx, callKey{}, note), method, req)
		outcome := audit.Success
		if tr, ok := res.(*mcp.CallToolResult); err != nil || note.failed || (ok && tr.IsError) {
			outcome = audit.Failure
		}
		if note.denied {
			outcome = audit.Denied
		}
		extra := req.GetExtra()
		switch {
		case extra == nil:
		case isTask:
			args, _ := json.Marshal(map[string]string{"task_id": task.Params.TaskID})
			if p, e, ok := t.callEvent(ctx, extra.TokenInfo, "export_report", args, outcome, 0, time.Since(start)); ok {
				e.TargetType, e.TargetID, e.Details["task"] = "mcp_task", method, method
				t.audit(ctx, p, e)
			}
		default:
			t.toolCalled(ctx, extra.TokenInfo, call.Params.Name, call.Params.Arguments, outcome, note.rows, time.Since(start))
		}
		return res, err
	}
}

// toolCalled writes one mcp.tool_called entry; calls without a principal (none reach a tool) are not logged.
func (t tools) toolCalled(ctx context.Context, ti *mcpauth.TokenInfo, name string, args json.RawMessage, outcome string, rows int, took time.Duration) {
	if p, e, ok := t.callEvent(ctx, ti, name, args, outcome, rows, took); ok {
		t.audit(ctx, p, e)
	}
}

// callEvent builds the mcp.tool_called entry of a call of tool name; ok is false without a principal or an audit
// writer.
func (t tools) callEvent(ctx context.Context, ti *mcpauth.TokenInfo, name string, args json.RawMessage, outcome string, rows int,
	took time.Duration) (authz.Principal, audit.Event, bool) {
	p, ok := tokenPrincipal(ti)
	if !ok || t.o.Audit == nil {
		return p, audit.Event{}, false
	}
	if len(name) > 64 { // unknown tools are logged too, under a bounded name
		name = name[:64]
	}
	var where struct {
		SiteID  uint32   `json:"site_id"`
		SiteIDs []uint32 `json:"site_ids"`
	}
	_ = json.Unmarshal(args, &where) // best effort: invalid arguments fail the call anyway
	if where.SiteID != 0 {
		where.SiteIDs = append(where.SiteIDs, where.SiteID)
	}
	cost := semantic.CostOf(ctx)
	readRows, readBytes := cost.Read()
	details := map[string]any{"tool": name, "args_hash": t.argsHash(p.OrgID, args), "rows": rows,
		"duration_ms": took.Milliseconds(), "via": p.Via, "read_rows": readRows, "read_bytes": readBytes}
	if a := p.AgentAccount; a != nil && p.Kind == authz.KindServiceAccount { // set by VerifyToken for agent tokens
		details["agent_id"], details["agent_group"] = p.ServiceAccountID, a.Group
	}
	if e, ok := ti.Extra[embedKey].(embedCall); ok { // embed.go: the profile and the subject as a keyed hash, never itself
		details["embed_profile_id"], details["embed_subject"] = e.profile, e.subject
	}
	if s := specs[name]; s != nil {
		// The classes the call read: the tool's own and those of the metrics and dimensions its queries compiled.
		classes := []string{string(s.Class)}
		if cost != nil {
			cost.AddClasses(classes...)
			classes = cost.Classes()
		}
		details["classes"] = classes
		if s.write() {
			details["args"] = redact(args, s.Redact)
		}
	}
	if len(where.SiteIDs) > 0 {
		details["site_ids"] = where.SiteIDs
	}
	e := audit.Event{OrgID: p.OrgID, Action: ToolCalledAction, TargetType: "mcp_tool", TargetID: name, Outcome: outcome, Details: details}
	if len(where.SiteIDs) == 1 {
		e.SiteID = where.SiteIDs[0]
	}
	return p, e, true
}

// argsHash identifies equal arguments (keys sorted) without storing them: keyed per org when the server has an id
// hasher, so filter values such as a user id cannot be guessed back from the log.
func (t tools) argsHash(orgID uint32, args json.RawMessage) string {
	var v any
	if json.Unmarshal(args, &v) == nil {
		if b, err := json.Marshal(v); err == nil {
			args = b
		}
	}
	if t.o.AuditIDs != nil {
		return t.o.AuditIDs.Hash(orgID, string(args))
	}
	sum := sha256.Sum256(args)
	return hex.EncodeToString(sum[:])
}

// redact returns a write tool's arguments with the free-text ones replaced.
func redact(args json.RawMessage, keys []string) map[string]any {
	m := map[string]any{}
	_ = json.Unmarshal(args, &m)
	for _, k := range keys {
		if _, ok := m[k]; ok {
			m[k] = "[redacted]"
		}
	}
	return m
}

type requestIDKey struct{}

// withRequestID gives an HTTP request its id: a proxy's X-Request-Id when it is a short plain token, else a new one.
// The id is echoed in the response and stored with the request's audit entries (Principal.RequestID).
func withRequestID(w http.ResponseWriter, r *http.Request) *http.Request {
	id := r.Header.Get("X-Request-Id")
	if !plainToken(id) {
		id = rand.Text()
	}
	w.Header().Set("X-Request-Id", id)
	return r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id))
}

func plainToken(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// principalWithRequest sets the request id of ctx (withRequestID), or a new one, on p.
func principalWithRequest(ctx context.Context, p authz.Principal) authz.Principal {
	if id, ok := ctx.Value(requestIDKey{}).(string); ok {
		p.RequestID = id
	} else {
		p.RequestID = rand.Text()
	}
	return p
}

// refusalAudit lets one denied mcp.tool_called entry per credential, reason and minute through for requests refused
// before any tool runs (scopeGate, stdio): the org has MCP off (reason mcp_off) or the token is a suspended agent's
// (agent_unsupervised). Enough to show who keeps trying, without a client's retry loop filling the audit log.
// ponytail: refusals within the minute are not counted; add a count to the entry if their volume matters.
var refusalAudit = iam.NewLimiter("mcp_refusal_audit", 0, time.Minute)

// Reasons of refusalAudit entries.
const (
	reasonMCPOff       = "mcp_off"
	reasonUnsupervised = "agent_unsupervised"
)

// auditRefused writes the denied entry of a request of p refused for reason, at most once a minute per credential
// (whichever endpoint it used) and reason.
func (t tools) auditRefused(ctx context.Context, p authz.Principal, reason string) {
	if t.o.Audit == nil || p.OrgID == 0 {
		return
	}
	key, _ := budgets(p)
	if _, ok := refusalAudit.Take(key+":"+reason, 1, time.Now()); ok {
		t.audit(ctx, p, audit.Event{OrgID: p.OrgID, Action: ToolCalledAction, TargetType: "mcp_tool", Outcome: audit.Denied,
			Details: map[string]any{"reason": reason, "via": authz.ViaMCP}})
	}
}
