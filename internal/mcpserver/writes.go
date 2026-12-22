package mcpserver

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

// The write machinery (MCP concept §4.2, §6.7). A write tool only translates its typed arguments (the input struct is
// its field allowlist: the schema rejects every other field) into /api/v1 requests and adnek's own diff (a plan);
// everything else happens here, the same for every write tool:
//
//   - dry_run returns the plan's diff and tier without side effects;
//   - client_ref makes a call idempotent per credential (the first result is returned again);
//   - the tier decides how the call is released: T0 runs, T1 needs a confirmation (a confirm_token, or a
//     multi-round-trip elicitation form for clients that support it), T2 an approval in adnek (pending_approvals and
//     /approve/<id>, internal/api approvals.go). write_mode propose turns T1 into T2; a service account with
//     write_without_confirmation skips T1, never T2;
//   - the requests run in process through api.Dispatch as the caller, so the REST permission checks, the handlers'
//     hidden checks and the REST audit apply unchanged.

// WriteStore keeps write references: client_ref results and used confirmations (internal/storage/postgres).
type WriteStore interface {
	// ClaimMCPWrite records w; when the credential already used w.Ref it returns that row and false.
	ClaimMCPWrite(ctx context.Context, w approval.WriteRef) (approval.WriteRef, bool, error)
	FinishMCPWrite(ctx context.Context, w approval.WriteRef) error
	ReleaseMCPWrite(ctx context.Context, w approval.WriteRef) error
}

// writable reports whether the server can offer write tools: the internal API to dispatch into, write references and
// approvals.
func writable(o Options) bool { return o.API != nil && o.Writes != nil && o.Approvals != nil }

// confirmTTL is how long a confirm_token is valid.
const confirmTTL = 10 * time.Minute

// WriteOptions are the arguments every write tool takes besides its own.
type WriteOptions struct {
	DryRun       bool   `json:"dry_run,omitempty" jsonschema:"true: return what would change (adnek's diff and the tier) without changing anything."`
	ClientRef    string `json:"client_ref,omitempty" jsonschema:"Your idempotency key for this change (1-200 characters, unique per change): a repeated call with the same client_ref returns the first result instead of changing anything again."`
	ConfirmToken string `json:"confirm_token,omitempty" jsonschema:"The confirm_token of a confirmation_required result: call again with the same arguments and this token once the user agreed."`
}

func (o WriteOptions) writeOptions() WriteOptions { return o }

// writeInput is the input of a write tool: its fields plus WriteOptions (embedded).
type writeInput interface{ writeOptions() WriteOptions }

// WriteResult is the result of every write tool.
type WriteResult struct {
	Status       string         `json:"status" jsonschema:"done: changed (result holds the new state); dry_run: nothing changed; confirmation_required: ask the user, then call again with confirm_token; approval_pending: a person approves it in adnek at approval_url, poll get_approval."`
	Tier         string         `json:"tier" jsonschema:"T0 runs directly, T1 needs a confirmation, T2 an approval in adnek."`
	Summary      string         `json:"summary"`
	Diff         *approval.Diff `json:"diff,omitempty" jsonschema:"What changes, from adnek's own data: action, object, label and fields (before/after)."`
	ConfirmToken string         `json:"confirm_token,omitempty"`
	ExpiresAt    *time.Time     `json:"expires_at,omitempty"`
	ApprovalID   string         `json:"approval_id,omitempty"`
	ApprovalURL  string         `json:"approval_url,omitempty" jsonschema:"Give this link to the user: the approval page in adnek (they sign in there)."`
	Result       any            `json:"result,omitempty" jsonschema:"done: the API's answer, e.g. the created object."`
	Replayed     bool           `json:"replayed,omitempty" jsonschema:"true: an earlier call with the same client_ref already did this; nothing changed now."`
	// apply_config_plan: the diff of each change and, once it ran, the outcome of each.
	Changes []approval.Diff `json:"changes,omitempty" jsonschema:"apply_config_plan: adnek's diff of each change, in plan order."`
	Items   []approval.Item `json:"items,omitempty" jsonschema:"apply_config_plan after running: the outcome of each change, in plan order."`
}

// writeResultTrusted / writeResultUntrusted mark the strings of WriteResult (registry Trusted / Untrusted).
var (
	writeResultTrusted = []string{"status", "tier", "confirm_token", "approval_id", "approval_url", "diff.action", "diff.object",
		"changes.action", "changes.object", "items.tool", "items.status"}
	// names and values written by members
	writeResultUntrusted = []string{"summary", "diff.label", "diff.fields", "result", "changes.label", "changes.fields", "items.error"}
)

// plan is what a write tool resolves its arguments to.
type plan struct {
	tier    Tier
	orgID   uint32
	summary string
	change  approval.Change   // Perm, Destructive, Diff and Requests; Tool and Args are set by the machinery
	batch   []approval.Change // apply_config_plan: its items (Tool and Args set), instead of change
}

// changes are the changes of pl: its one change, or the items of a plan.
func (pl plan) changes() []approval.Change {
	if pl.batch != nil {
		return pl.batch
	}
	return []approval.Change{pl.change}
}

// planner resolves a write tool's raw arguments for p (propose plans the changes of a proposal through it).
type planner func(t tools, ctx context.Context, p authz.Principal, args json.RawMessage) (plan, error)

// bindWrite registers write tool h: h checks p's access and plans the change, the machinery does the rest. It also
// sets s.plan for propose.
func bindWrite[In writeInput](h func(tools, context.Context, authz.Principal, In) (plan, error)) binder {
	planRaw := func(t tools, ctx context.Context, p authz.Principal, args json.RawMessage) (plan, error) {
		var in In
		dec := json.NewDecoder(strings.NewReader(string(args)))
		dec.DisallowUnknownFields() // the field allowlist, as the tool schema enforces it on direct calls
		if err := dec.Decode(&in); err != nil {
			return plan{}, fmt.Errorf("invalid arguments: %w", err)
		}
		if in.writeOptions() != (WriteOptions{}) {
			return plan{}, errors.New("a proposed change takes no dry_run, client_ref or confirm_token")
		}
		return checked(h(t, ctx, p, in))
	}
	b := binder{in: reflect.TypeFor[In](), out: reflect.TypeFor[WriteResult](), plan: planRaw}
	b.add = func(t tools, srv *mcp.Server, s *ToolSpec) {
		bind(func(t tools, ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, WriteResult, error) {
			p, err := principal(req)
			if err != nil {
				return nil, WriteResult{}, err
			}
			pl, err := checked(h(t, ctx, p, in))
			if err != nil {
				return nil, WriteResult{}, err
			}
			return t.write(ctx, req, p, s, in.writeOptions(), pl)
		}).add(t, srv, s)
	}
	return b
}

// checked validates the requests of a planned change against the REST schema (api.ValidateRequest), so dry_run, a
// confirmation or an approval never show a change the API would refuse as malformed. A plan's changes were checked
// one by one as they were planned.
func checked(pl plan, err error) (plan, error) {
	if err != nil || pl.batch != nil {
		return pl, err
	}
	for _, rq := range pl.change.Requests {
		if err := api.ValidateRequest(rq.Method, rq.Path, rq.Body); err != nil {
			return plan{}, err
		}
	}
	return pl, nil
}

// Replanner plans approved changes again when a person approves them (api.Options.Replan): run is the approver with
// the requester as Agent, so the plan reads the current state with what both may do. A change the requester's
// current restrictions rule out (toolsets, data classes, also of what an outbound change sends, write_mode read, the
// org's MCP ceiling) is refused with a plain error; a failure to read the state (unavailable, query limit, timeout)
// wraps approval.ErrUnavailable; any other planning error wraps approval.ErrStale: what the change
// would change was changed or removed since it was requested (a site in the trash, a channel no longer verified). The
// caller compares the new diff with the approved one.
func Replanner(o Options) func(ctx context.Context, run authz.Principal, c approval.Change) (approval.Change, error) {
	if o.Catalog == nil {
		o.Catalog = semantic.DefaultCatalog()
	}
	t := tools{o: o}
	return func(ctx context.Context, run authz.Principal, c approval.Change) (approval.Change, error) {
		s := specs[c.Tool]
		if s == nil || s.bind.plan == nil || run.Agent == nil {
			return c, fmt.Errorf("%s is not a change adnek can plan", c.Tool)
		}
		req := *run.Agent
		if err := offered(req, s); err != nil {
			return c, fmt.Errorf("the requester may no longer %s: %w", c.Tool, err)
		}
		if !authz.Covers(req.Policies[req.OrgID].MCPScopeCeiling, s.Perm) {
			return c, fmt.Errorf("the requester may no longer %s: %w", c.Tool, errWritesOff)
		}
		run.OrgID = req.OrgID // the plans read the requester's org
		pl, err := s.bind.plan(t, ctx, run, c.Args)
		var (
			ce classError
			ue unavailable
		)
		switch {
		case errors.As(err, &ce):
			return c, fmt.Errorf("the requester may no longer %s: %w", c.Tool, err)
		case errors.As(err, &ue), errors.Is(err, querylimit.ErrBusy), errors.Is(err, context.DeadlineExceeded),
			errors.Is(err, context.Canceled):
			return c, fmt.Errorf("%w: %s", approval.ErrUnavailable, c.Tool)
		case err != nil:
			return c, fmt.Errorf("%w: %s", approval.ErrStale, err.Error())
		}
		out := pl.change
		out.Tool, out.Args = c.Tool, c.Args
		return out, nil
	}
}

// controlArgs are the WriteOptions fields: they never change what a call does.
var controlArgs = []string{"dry_run", "client_ref", "confirm_token"}

// callArgs are a call's arguments without the control arguments, keys sorted (what a confirmation and a client_ref
// stand for).
func callArgs(raw json.RawMessage) json.RawMessage {
	m := map[string]any{}
	_ = json.Unmarshal(raw, &m)
	for _, k := range controlArgs {
		delete(m, k)
	}
	b, _ := json.Marshal(m)
	return b
}

func hashArgs(args json.RawMessage) string {
	sum := sha256.Sum256(args)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// effectiveTier is the tier a call of base tier runs at for p (concept §6.7).
func effectiveTier(base Tier, p authz.Principal) Tier {
	if base != T1 {
		return base
	}
	switch {
	case p.Cred.Restrictions.Mode() == authz.WritePropose:
		return T2
	case p.Kind == authz.KindServiceAccount && p.Cred.WriteWithoutConfirmation:
		return T0
	}
	return T1
}

// write releases and runs a planned call of tool s.
func (t tools) write(ctx context.Context, req *mcp.CallToolRequest, p authz.Principal, s *ToolSpec, opts WriteOptions, pl plan) (*mcp.CallToolResult, WriteResult, error) {
	args := callArgs(req.Params.Arguments)
	if pl.batch == nil {
		pl.change.Tool, pl.change.Args = s.Name, args
	}
	changes := pl.changes()
	for _, c := range changes { // every change of the tool, also private ones
		if !authz.Covers(p.Policies[pl.orgID].MCPScopeCeiling, specs[c.Tool].Perm) {
			return nil, WriteResult{}, errWritesOff
		}
	}
	tier := effectiveTier(pl.tier, p)
	res := WriteResult{Status: "dry_run", Tier: "T" + strconv.Itoa(int(tier)), Summary: pl.summary}
	if pl.batch == nil {
		res.Diff = &pl.change.Diff
	} else {
		for _, c := range changes {
			res.Changes = append(res.Changes, c.Diff)
		}
	}
	if opts.DryRun {
		return nil, res, nil
	}
	ref := approval.WriteRef{OrgID: pl.orgID, CredType: string(credType(p)), CredID: p.Cred.ID, Tool: s.Name, ArgsHash: hashArgs(args)}
	claimed := false
	if opts.ClientRef != "" {
		if len(opts.ClientRef) > 200 {
			return nil, WriteResult{}, errors.New("client_ref is too long (at most 200 characters)")
		}
		ref.Ref = "ref:" + opts.ClientRef
		old, fresh, err := t.o.Writes.ClaimMCPWrite(ctx, ref)
		if err != nil {
			slog.ErrorContext(ctx, "claim client_ref", "err", err)
			return nil, WriteResult{}, unavailable("could not check client_ref")
		}
		if !fresh {
			switch {
			case old.Tool != s.Name || old.ArgsHash != ref.ArgsHash:
				return nil, WriteResult{}, fmt.Errorf("client_ref %q was already used for a different call; use a new one per change", opts.ClientRef)
			case old.Result == nil:
				return nil, WriteResult{}, fmt.Errorf("a call with client_ref %q is still running; retry in a moment", opts.ClientRef)
			}
			var prev WriteResult
			if err := json.Unmarshal(old.Result, &prev); err != nil {
				return nil, WriteResult{}, unavailable("could not read the earlier result of this client_ref")
			}
			prev.Replayed = true
			return nil, prev, nil
		}
		claimed = true
	}
	finish := func(r WriteResult) { // the client_ref now stands for r
		if !claimed {
			return
		}
		claimed = false
		ref.Result, _ = json.Marshal(r)
		if err := t.o.Writes.FinishMCPWrite(ctx, ref); err != nil {
			slog.ErrorContext(ctx, "finish client_ref", "err", err)
		}
	}
	defer func() { // not finished: the call may be repeated with the same client_ref
		if claimed {
			if err := t.o.Writes.ReleaseMCPWrite(context.WithoutCancel(ctx), ref); err != nil {
				slog.ErrorContext(ctx, "release client_ref", "err", err)
			}
		}
	}()

	switch tier {
	case T1:
		if done, tr, out, err := t.confirm(ctx, req, p, s, pl, res); done {
			return tr, out, err
		}
	case T3:
		return nil, WriteResult{}, errors.New("this change is only possible in the adnek web UI")
	}
	// writes_per_hour counts what runs or waits for a person, a plan by its changes; dry runs and confirmation round
	// trips are free.
	if err := limits.take(p, len(changes), time.Now()); err != nil {
		return nil, WriteResult{}, err
	}
	if tier == T2 {
		out, err := t.requestApproval(ctx, p, approval.KindChange, pl.orgID, changeTitle(changes), "", nil, changes, res)
		if err == nil {
			finish(out)
		}
		return nil, out, err
	}
	if pl.batch != nil {
		out := t.dispatchPlan(ctx, p, changes, res)
		finish(out) // also a partial run: repeating it must not change twice
		return nil, out, nil
	}
	out, err := t.dispatch(ctx, p, pl.change, res)
	if err == nil {
		finish(out)
	}
	return nil, out, err
}

// dispatch runs the requests of change as p (api.Dispatch) and returns res with status done and the last answer.
func (t tools) dispatch(ctx context.Context, p authz.Principal, change approval.Change, res WriteResult) (WriteResult, error) {
	v, err := t.runChange(ctx, p, change)
	if err != nil {
		return WriteResult{}, err
	}
	res.Status, res.Result = "done", v
	return res, nil
}

// dispatchPlan runs the changes of a plan in order and stops at the first failure: res lists each change as done,
// failed or not_run, and status done only when all ran (failed otherwise; the REST API has no transactions across
// requests, so the changes before a failure stay).
func (t tools) dispatchPlan(ctx context.Context, p authz.Principal, changes []approval.Change, res WriteResult) WriteResult {
	res.Status = "done"
	for _, c := range changes {
		it := approval.Item{Tool: c.Tool, Status: approval.ItemNotRun}
		if res.Status == "done" {
			v, err := t.runChange(ctx, p, c)
			it.Status, it.Result = approval.ItemDone, v
			if err != nil {
				it.Status, it.Error, res.Status = approval.ItemFailed, err.Error(), "failed"
				res.Summary += fmt.Sprintf(" — change %d (%s) failed: %s; the changes before it ran, the ones after it did not.",
					len(res.Items)+1, c.Tool, err.Error())
			}
		}
		res.Items = append(res.Items, it)
	}
	return res
}

// runChange runs the requests of change as p (api.Dispatch) and returns the last answer. A failure after earlier
// requests of the change ran says which ran (approval.Change.Partly): update_site changes the site, then its privacy
// settings.
func (t tools) runChange(ctx context.Context, p authz.Principal, change approval.Change) (any, error) {
	client, _ := ctx.Value(clientCtxKey{}).(iam.Client)
	var out any
	for i, rq := range change.Requests {
		d, err := api.Dispatch(ctx, t.o.API, p, client, rq.Method, rq.Path, rq.Body)
		if err != nil {
			slog.ErrorContext(ctx, "dispatch", "tool", change.Tool, "err", err)
			return nil, errors.New(change.Partly(i, "the change failed"))
		}
		switch {
		case d.Status == http.StatusUnauthorized || d.Status == http.StatusForbidden || d.Status == http.StatusNotFound:
			return nil, deniedError(change.Partly(i, d.Problem()))
		case d.Status >= 500:
			return nil, errors.New(change.Partly(i, "the change failed: "+d.Problem()))
		case !d.OK():
			return nil, errors.New(change.Partly(i, d.Problem())) // validation and conflicts: the model can fix them
		}
		out = nil
		if len(d.Body) > 0 {
			var v any
			if err := json.Unmarshal(d.Body, &v); err == nil {
				out = v
			}
		}
	}
	return out, nil
}

// confirm handles a T1 call. done false: the call is confirmed (a valid confirm_token, or an accepted elicitation)
// and runs. Else it returns the answer: confirmation_required with a new token, an elicitation form for clients that
// support multi-round-trip requests (MCP 2026-07-28), or an error (bad, expired or used token, declined form).
func (t tools) confirm(ctx context.Context, req *mcp.CallToolRequest, p authz.Principal, s *ToolSpec, pl plan, res WriteResult) (bool, *mcp.CallToolResult, WriteResult, error) {
	argsHash := hashArgs(callArgs(req.Params.Arguments))
	var opts WriteOptions
	_ = json.Unmarshal(req.Params.Arguments, &opts)
	token := opts.ConfirmToken
	if token == "" && req.Params.RequestState != "" { // multi-round-trip: the token came back as the request state
		if r, ok := req.Params.InputResponses["confirm"].(*mcp.ElicitResult); ok {
			if r.Action != "accept" {
				return true, nil, WriteResult{}, errors.New("the user did not confirm the change; nothing changed")
			}
			token = req.Params.RequestState
		}
	}
	if token != "" {
		nonce, err := t.checkConfirmToken(token, p, pl.orgID, s.Name, argsHash, time.Now())
		if err != nil {
			return true, nil, WriteResult{}, err
		}
		_, fresh, err := t.o.Writes.ClaimMCPWrite(ctx, approval.WriteRef{OrgID: pl.orgID, CredType: string(credType(p)), CredID: p.Cred.ID,
			Ref: "confirm:" + nonce, Tool: s.Name, ArgsHash: argsHash, Result: json.RawMessage(`true`)})
		switch {
		case err != nil:
			slog.ErrorContext(ctx, "claim confirmation", "err", err)
			return true, nil, WriteResult{}, unavailable("could not check the confirmation")
		case !fresh:
			return true, nil, WriteResult{}, errors.New("this confirm_token was already used; call again without it for a new confirmation")
		}
		return false, nil, WriteResult{}, nil
	}
	exp := time.Now().Add(confirmTTL)
	token = t.confirmToken(p, pl.orgID, s.Name, argsHash, exp)
	if elicitForm(req) {
		return true, &mcp.CallToolResult{RequestState: token, InputRequests: mcp.InputRequestMap{"confirm": &mcp.ElicitParams{
			Mode: "form", Message: "Confirm this change in adnek: " + pl.summary,
			RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		}}}, WriteResult{}, nil
	}
	res.Status, res.ConfirmToken, res.ExpiresAt = "confirmation_required", token, &exp
	return true, nil, res, nil
}

// elicitForm reports whether the client takes a form elicitation as a multi-round-trip input request (protocol
// 2026-07-28 or later and the elicitation capability with form mode).
func elicitForm(req *mcp.CallToolRequest) bool {
	c := req.ClientCapabilities()
	return req.ProtocolVersion() >= "2026-07-28" && c != nil && c.Elicitation != nil &&
		(c.Elicitation.Form != nil || c.Elicitation.URL == nil)
}

// confirmToken signs (credential, org, tool, args hash, expiry, nonce): a confirmation for exactly this call.
func (t tools) confirmToken(p authz.Principal, orgID uint32, tool, argsHash string, exp time.Time) string {
	payload := strings.Join([]string{"v1", string(credType(p)), strconv.FormatInt(p.Cred.ID, 10), strconv.FormatUint(uint64(orgID), 10),
		tool, argsHash, strconv.FormatInt(exp.Unix(), 10), rand.Text()}, "|")
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + base64.RawURLEncoding.EncodeToString(t.sign(payload))
}

// checkConfirmToken verifies a token for this call and returns its nonce.
func (t tools) checkConfirmToken(token string, p authz.Principal, orgID uint32, tool, argsHash string, now time.Time) (string, error) {
	bad := deniedError("invalid confirm_token: call again without it for a new confirmation")
	enc, sig, ok := strings.Cut(token, ".")
	raw, err1 := base64.RawURLEncoding.DecodeString(enc)
	mac, err2 := base64.RawURLEncoding.DecodeString(sig)
	if !ok || err1 != nil || err2 != nil || !hmac.Equal(mac, t.sign(string(raw))) {
		return "", bad
	}
	f := strings.Split(string(raw), "|")
	if len(f) != 8 || f[0] != "v1" || f[1] != string(credType(p)) || f[2] != strconv.FormatInt(p.Cred.ID, 10) ||
		f[3] != strconv.FormatUint(uint64(orgID), 10) || f[4] != tool {
		return "", bad
	}
	if f[5] != argsHash {
		return "", deniedError("the confirm_token is for other arguments: call again without it to confirm this change")
	}
	if exp, err := strconv.ParseInt(f[6], 10, 64); err != nil || now.Unix() > exp {
		return "", deniedError("the confirm_token expired (10 minutes): call again without it for a new confirmation")
	}
	return f[7], nil
}

func (t tools) sign(payload string) []byte {
	m := hmac.New(sha256.New, t.confirmKey)
	m.Write([]byte(payload))
	return m.Sum(nil)
}

// requestApproval files an approval (a T2 change or a proposal) for p and returns res as approval_pending.
func (t tools) requestApproval(ctx context.Context, p authz.Principal, kind string, orgID uint32, title, rationale string,
	evidence []approval.Evidence, changes []approval.Change, res WriteResult,
) (WriteResult, error) {
	if p.UserID == 0 && p.ServiceAccountID == 0 {
		return WriteResult{}, errors.New("this credential has no user or service account who could approve; use a personal token or OAuth")
	}
	a := approval.Approval{ID: rand.Text(), OrgID: orgID, Kind: kind, CredType: credType(p), CredID: p.Cred.ID,
		ClientID: p.Cred.ClientID, Title: truncateRunes(title, 200), Rationale: rationale, Evidence: evidence, Changes: changes,
		ExpiresAt: time.Now().Add(approval.TTL(kind, p))}
	if p.Kind == authz.KindUser {
		a.UserID = p.UserID
	} else {
		a.ServiceAccountID = p.ServiceAccountID
	}
	for _, c := range changes {
		a.Destructive = a.Destructive || c.Destructive
	}
	t.expireApprovals(ctx, orgID)
	a, err := t.o.Approvals.CreateApproval(ctx, a, approval.MaxOpen)
	if errors.Is(err, approval.ErrTooMany) {
		return WriteResult{}, deniedError(err.Error())
	}
	if err != nil {
		slog.ErrorContext(ctx, "create approval", "err", err)
		return WriteResult{}, unavailable("could not file the approval")
	}
	tools := make([]string, len(changes))
	for i, c := range changes {
		tools[i] = c.Tool
	}
	t.audit(ctx, p, audit.Event{OrgID: orgID, Action: "approval.requested", TargetType: "approval", TargetID: a.ID,
		Details: map[string]any{"kind": kind, "tools": tools, "destructive": a.Destructive, "via": "mcp"}})
	exp := a.ExpiresAt
	res.Status, res.ApprovalID, res.ApprovalURL, res.ExpiresAt = "approval_pending", a.ID, t.approvalURL(a.ID), &exp
	return res, nil
}

// changeTitle is the title of an approval of changes in adnek's own words: action, kind of object and count. Names
// chosen by the client (a goal's name, a note) appear only in the diff, never in the heading of the approval page.
func changeTitle(changes []approval.Change) string {
	if len(changes) != 1 {
		return fmt.Sprintf("Apply %d changes", len(changes))
	}
	d := changes[0].Diff
	verb := map[string]string{"create": "Create", "update": "Change", "delete": "Delete", "send": "Send"}[d.Action]
	return cmp.Or(verb, "Change") + " " + strings.ReplaceAll(d.Object, "_", " ")
}

func (t tools) approvalURL(id string) string {
	return strings.TrimRight(t.o.BaseURL, "/") + "/approve/" + id
}

// expireApprovals marks org's overdue approvals expired (audited), as the API does when it lists them.
func (t tools) expireApprovals(ctx context.Context, orgID uint32) {
	gone, err := t.o.Approvals.ExpireApprovals(ctx, orgID)
	if err != nil {
		slog.WarnContext(ctx, "expire approvals", "err", err)
	}
	for _, a := range gone {
		api.ExpiredAudit(ctx, t.o.Audit, a)
	}
}

// truncateRunes cuts s to n characters including a trailing "…" that marks the cut (clip.Runes cuts silently).
// It never splits a character: []rune decodes whole ones.
func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// jsonBody marshals a request body.
func jsonBody(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// fieldsOf lists the non-zero exported JSON fields of v as a diff of a new object (Before empty), or between before
// and after (both structs of the same type) when before is given: only the fields that differ.
func fieldsOf(before, after any) []approval.Field {
	out := []approval.Field{}
	av := reflect.Indirect(reflect.ValueOf(after))
	var bv reflect.Value
	if before != nil {
		bv = reflect.Indirect(reflect.ValueOf(before))
	}
	for i := range av.NumField() {
		f := av.Type().Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.Anonymous && name == "" && f.Type.Kind() == reflect.Struct { // embedded: its fields are the diff's own, as in JSON
			var b any
			if bv.IsValid() {
				b = bv.Field(i).Interface()
			}
			out = append(out, fieldsOf(b, av.Field(i).Interface())...)
			continue
		}
		if name == "" || name == "-" || !f.IsExported() {
			continue
		}
		a := av.Field(i)
		if !bv.IsValid() {
			if !a.IsZero() {
				f := approval.Field{Field: name}
				f.After, f.AfterRefs = split(plain(a))
				out = append(out, f)
			}
			continue
		}
		b := bv.Field(i)
		if !reflect.DeepEqual(plain(a), plain(b)) {
			f := approval.Field{Field: name}
			f.Before, f.BeforeRefs = split(plain(b))
			f.After, f.AfterRefs = split(plain(a))
			out = append(out, f)
		}
	}
	return out
}

// split takes recipients (targets) apart into their labels, the diff's value, and their refs.
func split(v any) (any, []string) {
	if t, ok := v.(targets); ok {
		return t.labels, t.refs
	}
	return v, nil
}

// plain dereferences pointers (nil stays nil) for diffs.
func plain(v reflect.Value) any {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	return v.Interface()
}

// unavailable is a failure to read the current state (storage, engine): the message the caller sees, and for an
// approval a reason to try again later, never one to close it as stale (Replanner).
type unavailable string

func (e unavailable) Error() string { return string(e) }
