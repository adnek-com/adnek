package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/i18n"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// Problem is an RFC 9457 problem with adnek's problem types: forbidden, session_required,
// mfa_required, policy_denied, visitor_data, insufficient_scope, reauth_required (with method), csrf, rate_limited,
// agent_mcp_only, agent_unsupervised, network_not_allowed, pow_required (with challenge and bits).
type Problem struct {
	huma.ErrorModel
	Method    string `json:"method,omitempty" doc:"reauth_required: how to re-authenticate (any)"`
	Challenge string `json:"challenge,omitempty" doc:"pow_required: the proof-of-work challenge (POST /api/v1/auth/login)"`
	Bits      int    `json:"bits,omitempty" doc:"pow_required: leading zero bits SHA-256 of challenge:counter must have"`
	headers   http.Header
}

// GetHeaders implements huma.HeadersError.
func (p *Problem) GetHeaders() http.Header { return p.headers }

func problem(status int, typ, detail string) *Problem {
	return &Problem{ErrorModel: huma.ErrorModel{Type: typ, Title: http.StatusText(status), Status: status, Detail: detail}}
}

func (p *Problem) withHeader(k, v string) *Problem {
	if p.headers == nil {
		p.headers = http.Header{}
	}
	p.headers.Set(k, v)
	return p
}

// errNotFound is the single 404 body for unknown resources and resources the principal cannot see (§6.6).
func errNotFound(what string) error { return huma.Error404NotFound(what + " not found") }

func errUnauthorized() error {
	return problem(http.StatusUnauthorized, "unauthorized", "missing or invalid credential").withHeader("WWW-Authenticate", "Bearer")
}

func rateLimited(retryAfter time.Duration) error {
	secs := max(int(retryAfter.Round(time.Second)/time.Second), 1)
	return problem(http.StatusTooManyRequests, "rate_limited", "too many attempts; try again later").
		withHeader("Retry-After", strconv.Itoa(secs))
}

var reasonDetail = map[string]string{
	authz.ReasonSessionRequired: "this operation needs a browser session; tokens cannot change accounts, credentials or security settings",
	authz.ReasonVisitorData:     "visitor-level data needs the visitor data add-on and the site's visitor log switch",
	authz.ReasonPolicy:          "an organisation policy blocks this operation",
	authz.ReasonMFARequired:     "this organisation requires a second factor (passkey or authenticator app); enrol one under Account",
	authz.ReasonSSORequired:     "this organisation requires single sign-on; tokens work again after your next SSO sign-in",
	authz.ReasonSiteRestricted:  "a credential restricted to some sites cannot change organization-wide settings",
}

// decisionError maps a denied authz decision to the §6.6 response.
func decisionError(d authz.Decision) error {
	switch d.Outcome {
	case authz.NotFound:
		return errNotFound("resource")
	case authz.InsufficientScope:
		scopes := make([]string, len(d.Scopes))
		for i, s := range d.Scopes {
			scopes[i] = string(s)
		}
		return problem(http.StatusForbidden, "insufficient_scope", "the token lacks scope "+strings.Join(scopes, " ")).
			withHeader("WWW-Authenticate", fmt.Sprintf(`Bearer error="insufficient_scope", scope=%q`, strings.Join(scopes, " ")))
	case authz.ReauthRequired:
		if d.Method == "sso" { // SSO required (§5.7): sign in through the org's connection (GET /api/v1/auth/sso/start)
			p := problem(http.StatusUnauthorized, authz.ReasonSSORequired, "this organisation requires single sign-on; continue with SSO (GET /api/v1/auth/sso/start)")
			p.Method = d.Method
			return p
		}
		p := problem(http.StatusUnauthorized, authz.ReasonReauth, "confirm your identity again (POST /api/v1/auth/reauth)")
		p.Method = d.Method
		return p
	}
	detail, ok := reasonDetail[d.Reason]
	if !ok {
		detail = "your role does not include " + string(d.Perm)
	}
	return problem(http.StatusForbidden, d.Reason, detail)
}

// iamError maps iam errors to responses; unexpected errors are logged and become 500.
func iamError(ctx context.Context, err error) error {
	var rl *iam.RateLimitError
	var pw *iam.PoWRequiredError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &rl):
		return rateLimited(rl.RetryAfter)
	case errors.As(err, &pw):
		p := problem(http.StatusPreconditionRequired, "pow_required", "too many failed sign-ins for this account; solve the challenge and try again")
		p.Challenge, p.Bits = pw.Challenge, pw.Bits
		return p
	case errors.Is(err, iam.ErrNotFound):
		return errNotFound("resource")
	case errors.Is(err, iam.ErrInvalidCredentials):
		return problem(http.StatusUnauthorized, "invalid_credentials", "invalid email, password or code")
	case errors.Is(err, iam.ErrUnauthenticated):
		return problem(http.StatusUnauthorized, "unauthorized", "the login attempt expired; start again")
	case errors.Is(err, iam.ErrLinkInvalid):
		return problem(http.StatusBadRequest, "invalid_link", "the link is invalid, expired or already used")
	case errors.Is(err, iam.ErrInvitationInvalid):
		return errNotFound("invitation")
	case errors.Is(err, iam.ErrLastOwner):
		return problem(http.StatusConflict, "last_owner", "an organisation must keep at least one owner")
	case errors.Is(err, iam.ErrConflict):
		return problem(http.StatusConflict, "conflict", "already exists")
	case errors.Is(err, iam.ErrEmailNotVerified):
		return problem(http.StatusForbidden, "email_not_verified", "verify your email address before joining another organisation")
	case errors.Is(err, iam.ErrForbidden):
		return problem(http.StatusForbidden, authz.ReasonRole, strings.TrimPrefix(err.Error(), "iam: "))
	case errors.Is(err, iam.ErrInvalidInput):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), "iam: invalid input: "))
	case errors.Is(err, iam.ErrDisabled):
		return huma.Error503ServiceUnavailable("passkeys and authenticator apps need ADNEK_SECRET_KEY (and ADNEK_BASE_URL for passkeys)")
	}
	slog.ErrorContext(ctx, "iam", "err", err)
	return huma.Error500InternalServerError("operation failed")
}

type clientKey struct{}

// client returns the caller's address and reduced user agent, set by the auth middleware.
func client(ctx context.Context) iam.Client {
	c, _ := ctx.Value(clientKey{}).(iam.Client)
	return c
}

// authMiddleware authenticates every operation (§4.3). Operations with Metadata["auth"] == "optional" (the auth
// tag, invitation preview) run without a principal. Unsafe requests without an Authorization header (cookie
// sessions and anonymous auth endpoints) must pass Go's cross-origin protection (CSRF, §5.5).
func (h *handlers) authMiddleware() func(huma.Context, func(huma.Context)) {
	csrf := http.NewCrossOriginProtection()
	return func(hctx huma.Context, next func(huma.Context)) {
		r, _ := humago.Unwrap(hctx)
		if d, ok := dispatchedPrincipal(r.Context()); ok { // an in-process call (dispatch.go): its principal as given
			ctx := context.WithValue(r.Context(), langKey{}, i18n.FromAcceptLanguage(""))
			h.authenticated(hctx, context.WithValue(ctx, clientKey{}, d.client), d.p, nil, next)
			return
		}
		optional := hctx.Operation() != nil && hctx.Operation().Metadata["auth"] == "optional"
		if r.Header.Get("Authorization") == "" {
			if err := csrf.Check(r); err != nil {
				writeErr(hctx, problem(http.StatusForbidden, "csrf", "cross-origin request rejected"))
				return
			}
		}
		ctx := context.WithValue(hctx.Context(), langKey{}, i18n.FromAcceptLanguage(r.Header.Get("Accept-Language")))
		if h.o.Auth != nil {
			ctx = context.WithValue(ctx, clientKey{}, h.o.Auth.Client(r))
		}
		if h.o.Auth == nil {
			if optional {
				next(huma.WithContext(hctx, ctx))
				return
			}
			writeErr(hctx, errUnauthorized())
			return
		}
		p, sess, err := h.o.Auth.Authenticate(r, true)
		var rl *iam.RateLimitError
		switch {
		case err == nil:
		case optional && (errors.Is(err, auth.ErrNoCredential) || errors.Is(err, iam.ErrUnauthenticated)):
			next(huma.WithContext(hctx, ctx)) // e.g. login with an expired cookie
			return
		case errors.Is(err, iam.ErrAgentUnsupervised):
			writeErr(hctx, problem(http.StatusForbidden, "agent_unsupervised",
				"this agent is suspended because it has no supervisor; an owner or admin must assign one under Settings › AI access"))
			return
		case errors.Is(err, iam.ErrNetworkNotAllowed):
			writeErr(hctx, problem(http.StatusForbidden, "network_not_allowed",
				"this agent's token is not allowed from this network; see the agent's allowed networks under Settings › AI access"))
			return
		case errors.Is(err, auth.ErrNoCredential), errors.Is(err, iam.ErrUnauthenticated):
			writeErr(hctx, errUnauthorized())
			return
		case errors.As(err, &rl):
			writeErr(hctx, rateLimited(rl.RetryAfter))
			return
		default:
			slog.ErrorContext(ctx, "credential lookup failed", "err", err)
			writeErr(hctx, problem(http.StatusInternalServerError, "about:blank", "credential lookup failed"))
			return
		}
		// Agents are MCP-only (MCP concept §12): on the REST API their token would skip the MCP controls (ceiling,
		// mcp_enabled, data classes, restrictions). Authenticate never sets Via, so this refuses every agent credential a
		// request presents itself; a principal the MCP server dispatches in-process to a handler has Via mcp and passes.
		if p.AgentAccount != nil && p.Via != authz.ViaMCP {
			writeErr(hctx, problem(http.StatusForbidden, "agent_mcp_only",
				"agent tokens work over MCP only; connect the agent to /mcp or /mcp/readonly"))
			return
		}
		if p.Cred.Type == authz.CredLegacyToken {
			hctx.SetHeader("Deprecation", "true")
			hctx.SetHeader("Sunset", auth.Sunset)
		}
		h.authenticated(hctx, ctx, p, sess, next)
	}
}

// authenticated runs the operation for principal p.
func (h *handlers) authenticated(hctx huma.Context, ctx context.Context, p authz.Principal, sess *iam.Session, next func(huma.Context)) {
	ctx = authz.WithPrincipal(ctx, p)
	// Row-level security (fail-closed): an org-bound credential is scoped to its org by authz.Tenant. Any other
	// request starts with no org, so tenant tables look empty, and is scoped to the org an authorization allowed
	// (require); on an org route of a member, to the org in the path at once.
	if p.OrgID == 0 {
		ctx = authz.WithRequestTenant(ctx)
		if org, ok := h.pathOrg(ctx, hctx); ok {
			if _, member := p.Grants.Orgs[org]; member {
				authz.Scope(ctx, org)
			}
		}
	}
	if sess != nil {
		ctx = auth.WithSession(ctx, sess)
	}
	next(huma.WithContext(hctx, ctx))
}

// writeErr writes a problem from a middleware (handlers just return their errors).
func writeErr(hctx huma.Context, err error) {
	var p *Problem
	if !errors.As(err, &p) {
		p = problem(http.StatusInternalServerError, "about:blank", "internal error")
	}
	localize(&p.ErrorModel, i18n.FromAcceptLanguage(hctx.Header("Accept-Language")))
	for k, v := range p.headers {
		hctx.SetHeader(k, v[0])
	}
	hctx.SetHeader("Content-Type", "application/problem+json")
	hctx.SetStatus(p.Status)
	_ = json.NewEncoder(hctx.BodyWriter()).Encode(p)
}

// principal returns the authenticated principal (the middleware guarantees one on non-optional operations).
func principal(ctx context.Context) (authz.Principal, error) {
	p, ok := authz.FromContext(ctx)
	if !ok {
		return p, errUnauthorized()
	}
	return p, nil
}

// require decides perm on r for the request's principal (authz.Decide, §3.4); handlers never compare roles or
// scopes themselves. Denials of non-read permissions are audited (§4.8). An allowed session request records
// activity in the org for its idle timeout (§5.5).
func (h *handlers) require(ctx context.Context, perm authz.Permission, r authz.Resource, flags ...authz.Flag) (authz.Principal, error) {
	p, err := principal(ctx)
	if err != nil {
		return p, err
	}
	d := authz.Decide(p, perm, r, flags...)
	if !d.Allowed() {
		if authz.Writes(perm) {
			h.audit(ctx, audit.Event{OrgID: r.OrgID, SiteID: r.SiteID, Action: "authz.denied", Outcome: audit.Denied,
				Details: map[string]any{"permission": string(perm), "reason": d.Reason}})
		}
		return p, decisionError(d)
	}
	authz.Scope(ctx, r.OrgID) // row-level security: the request now reads and writes this org
	h.touchOrg(ctx, p, r.OrgID)
	return p, nil
}

// account checks an operation on the caller's own account (/me): session only for everything but GET /me.
func account(ctx context.Context, flags ...authz.Flag) (authz.Principal, *iam.Session, error) {
	p, err := principal(ctx)
	if err != nil {
		return p, nil, err
	}
	if d := authz.DecideAccount(p, flags...); !d.Allowed() {
		return p, nil, decisionError(d)
	}
	sess, _ := auth.SessionFrom(ctx)
	if len(flags) > 0 && sess == nil {
		return p, nil, decisionError(authz.Decision{Outcome: authz.Forbidden, Reason: authz.ReasonSessionRequired})
	}
	return p, sess, nil
}

func (h *handlers) touchOrg(ctx context.Context, p authz.Principal, orgID uint32) {
	if p.Cred.Type != authz.CredSession || h.o.IAM == nil || orgID == 0 {
		return
	}
	if last, ok := p.OrgActivity[orgID]; ok && time.Since(last) < time.Minute {
		return
	}
	if err := h.o.IAM.TouchOrg(ctx, p.Cred.ID, orgID); err != nil {
		slog.WarnContext(ctx, "touch session org", "err", err)
	}
}

// site loads a site and authorizes perm on it. Unknown sites and sites the principal cannot see are the same 404.
func (h *handlers) site(ctx context.Context, perm authz.Permission, id uint32, flags ...authz.Flag) (authz.Principal, sites.Site, error) {
	list, err := h.o.Sites.SitesByIDs(ctx, []uint32{id})
	if err != nil {
		slog.ErrorContext(ctx, "load site", "err", err)
		return authz.Principal{}, sites.Site{}, huma.Error500InternalServerError("could not check site access")
	}
	if len(list) == 0 {
		if _, err := principal(ctx); err != nil {
			return authz.Principal{}, sites.Site{}, err
		}
		return authz.Principal{}, sites.Site{}, errNotFound("site")
	}
	s := list[0]
	p, err := h.require(ctx, perm, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled), flags...)
	if err != nil {
		var pe *Problem
		if !errors.As(err, &pe) { // keep the 404 wording of this endpoint
			return p, s, errNotFound("site")
		}
	}
	return p, s, err
}

// readableOrgs is where a principal may look for sites: the token's org, or every org of a session user. A
// handler that walks them reads each with authz.WithTenant(ctx, org): a session request spans its orgs one at a time.
func readableOrgs(p authz.Principal) []uint32 {
	if p.OrgID != 0 {
		return []uint32{p.OrgID}
	}
	out := make([]uint32, 0, len(p.Grants.Orgs))
	for id := range p.Grants.Orgs {
		out = append(out, id)
	}
	return out
}

// audit writes an event with the request's actor, credential and client filled in.
func (h *handlers) audit(ctx context.Context, e audit.Event) {
	if h.o.Audit == nil {
		return
	}
	c := client(ctx)
	e.IP, e.UserAgent = c.IP, c.UserAgent
	if p, ok := authz.FromContext(ctx); ok && (p.Via == authz.ViaMCP || p.Agent != nil) { // MCP write tools (dispatch.go)
		d := map[string]any{"via": "mcp"}
		for k, v := range e.Details {
			d[k] = v
		}
		if p.Agent != nil { // an approved change: the requesting credential, the actor is the approver
			d["requested_by"] = map[string]any{"credential_type": p.Agent.Cred.Type, "credential_id": p.Agent.Cred.ID}
		}
		e.Details = d
	}
	if p, ok := authz.FromContext(ctx); ok && e.ActorType == "" {
		e.CredentialType, e.CredentialID, e.OAuthClientID = string(p.Cred.Type), p.Cred.ID, p.Cred.ClientID
		if e.RequestID == "" {
			e.RequestID = p.RequestID
		}
		switch p.Kind {
		case authz.KindUser:
			e.ActorType, e.ActorID = audit.ActorUser, p.UserID
			if e.ActorLabel == "" && h.o.IAM != nil {
				if u, err := h.o.IAM.User(ctx, p.UserID); err == nil {
					e.ActorLabel = u.Email
				}
			}
		case authz.KindServiceAccount:
			e.ActorType, e.ActorID = audit.ActorServiceAccount, p.ServiceAccountID
			if e.ActorLabel == "" && h.o.IAM != nil {
				if sa, err := h.o.IAM.ServiceAccount(ctx, p.OrgID, p.ServiceAccountID); err == nil {
					e.ActorLabel = sa.Name // the name at the time, kept after the account is deleted
				}
			}
		}
	}
	if e.ActorType == "" {
		e.ActorType = audit.ActorAnonymous
	}
	h.o.Audit.Write(ctx, e)
}

// needIAM answers 503 while the IAM service is not wired (OpenAPI generation, unit tests).
func (h *handlers) needIAM() error {
	if h.o.IAM == nil {
		return huma.Error503ServiceUnavailable("user management is not available")
	}
	return nil
}

// ResourceOrgStore resolves the org of a resource addressed by id, in any org (a pre-org lookup; 0 = unknown).
type ResourceOrgStore interface {
	ResourceOrg(ctx context.Context, kind string, id int64) (uint32, error)
}

// pathResources are the routes that address a resource by id without its org or site in the path: the request is
// scoped to the resource's org (for a member) before the handler reads it. Site routes are scoped by h.site.
var pathResources = []struct{ prefix, param, kind string }{
	{"/api/v1/dashboards/{id}", "id", "dashboard"},
	{"/api/v1/segments/{id}", "id", "segment"},
	{"/api/v1/annotations/{id}", "id", "annotation"},
	{"/api/v1/custom-reports/{id}", "id", "custom_report"},
}

// pathOrg is the org a request path names: the org of an org route (/api/v1/orgs/{org_id}/… or /api/v1/orgs/{id}/…),
// or the org of the resource of a pathResources route.
func (h *handlers) pathOrg(ctx context.Context, hctx huma.Context) (uint32, bool) {
	op := hctx.Operation()
	if op == nil {
		return 0, false
	}
	param, kind := "org_id", ""
	if strings.HasPrefix(op.Path, "/api/v1/orgs/{id}") {
		param = "id"
	}
	for _, r := range pathResources {
		if strings.HasPrefix(op.Path, r.prefix) {
			param, kind = r.param, r.kind
		}
	}
	id, err := strconv.ParseInt(hctx.Param(param), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	if kind == "" {
		if id > math.MaxUint32 {
			return 0, false
		}
		return uint32(id), true
	}
	if h.o.ResourceOrgs == nil {
		return 0, false
	}
	org, err := h.o.ResourceOrgs.ResourceOrg(ctx, kind, id)
	if err != nil {
		slog.WarnContext(ctx, "resolve resource org", "kind", kind, "err", err) // the request stays unscoped: 404
	}
	return org, org != 0
}
