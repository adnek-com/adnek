package oauth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// DefaultScope is requested when the client sends none (PRM scopes_supported, §7.2).
const DefaultScope = authz.StatsRead

// Consent durations in days (§7.4).
var durations = []int{1, 30} // at most MaxGrantAge

// authRequest is a validated authorization request.
type authRequest struct {
	client      Client
	redirectURI string
	state       string
	challenge   string
	resource    string
	readOnly    bool // the request named /mcp/readonly: the grant gets write_mode read (MCP concept §6.3)
	scopes      []authz.Permission
}

// localError means the client or redirect URI could not be validated: show a page, never redirect (§7.4).
type localError struct{ desc string }

func (e *localError) Error() string { return e.desc }

// parseAuthorize validates an authorization request. Errors: *localError (no redirect), *redirectError
// (redirect with error, state and iss) or a store failure.
func (s *Server) parseAuthorize(r *http.Request, q url.Values) (*authRequest, error) {
	c, err := s.client(r, q.Get("client_id"))
	if errors.Is(err, errInvalidClient) {
		return nil, &localError{err.Error()}
	}
	if err != nil {
		return nil, err
	}
	ar := &authRequest{client: c, redirectURI: q.Get("redirect_uri"), state: q.Get("state")}
	switch {
	case ar.redirectURI == "" && len(c.RedirectURIs) == 1:
		ar.redirectURI = c.RedirectURIs[0]
	case ar.redirectURI == "" || !matchRedirect(c.RedirectURIs, ar.redirectURI):
		return nil, &localError{"redirect_uri is missing or not registered for this client"}
	}
	re := func(code, desc string) (*authRequest, error) { return ar, &redirectError{code: code, desc: desc} }
	if q.Get("response_type") != "code" {
		return re("unsupported_response_type", "response_type must be code")
	}
	ar.challenge = q.Get("code_challenge")
	if q.Get("code_challenge_method") != "S256" || !validChallenge(ar.challenge) {
		return re("invalid_request", "PKCE with code_challenge_method=S256 is required")
	}
	res, ok := s.resource(q.Get("resource"))
	if !ok {
		return re("invalid_target", "resource must be "+s.mcp+", "+s.MCPReadOnlyResource()+" or "+s.api)
	}
	ar.resource = res
	ar.readOnly = q.Get("resource") != "" && canonical(q.Get("resource")) == canonical(s.MCPReadOnlyResource())
	if ar.scopes, err = parseScope(q.Get("scope"), res == s.mcp); err != nil {
		return re("invalid_scope", err.Error())
	}
	return ar, nil
}

// redirectError is an RFC 6749 error reported to the client through its validated redirect URI.
type redirectError struct{ code, desc string }

func (e *redirectError) Error() string { return e.code + ": " + e.desc }

// resource maps the resource parameter to a canonical URI; missing means /mcp (CIMD and DCR clients, §7.4).
// /mcp/readonly is /mcp: the same audience, so its tokens work on both endpoints (the endpoint, not the token,
// makes them read-only). Scheme and host are compared case-insensitively.
func (s *Server) resource(v string) (string, bool) {
	if v == "" {
		return s.mcp, true
	}
	for _, c := range []string{s.mcp, s.api, s.MCPReadOnlyResource()} {
		if canonical(v) == canonical(c) {
			return strings.TrimSuffix(c, readOnlyPath), true
		}
	}
	return "", false
}

// readOnlyPath is the path of /mcp/readonly below /mcp.
const readOnlyPath = "/readonly"

// MCPReadOnlyResource is the URI of the read-only MCP endpoint ({base}/mcp/readonly): it has its own protected
// resource metadata (MCP clients check that its resource is the URL they connect to) and maps to MCPResource.
func (s *Server) MCPReadOnlyResource() string { return s.mcp + readOnlyPath }

// sameResource reports whether the resource parameter v names the canonical resource res.
func (s *Server) sameResource(v, res string) bool {
	r, ok := s.resource(v)
	return ok && r == res
}

func canonical(v string) string {
	u, err := url.Parse(v)
	if err != nil {
		return ""
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	return u.String()
}

// parseScope parses a space-separated scope list: OAuth-grantable scopes only (§3.3; with mcp the /mcp audience's, MCP
// concept §6.5). offline_access is ignored
// (refresh tokens are always issued); empty means DefaultScope.
func parseScope(v string, mcp bool) ([]authz.Permission, error) {
	var in []string
	for f := range strings.FieldsSeq(v) {
		if f != "offline_access" {
			in = append(in, f)
		}
	}
	if len(in) == 0 {
		return []authz.Permission{DefaultScope}, nil
	}
	out, err := authz.ParseScopes(in)
	if err != nil {
		return nil, err
	}
	for _, p := range out {
		if !authz.OAuthGrantable(p) && !(mcp && authz.OAuthGrantableMCP(p)) {
			return nil, errors.New("scope " + string(p) + " cannot be granted to OAuth clients")
		}
	}
	return out, nil
}

func validChallenge(c string) bool {
	if len(c) != 43 { // base64url(SHA-256) without padding
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(c)
	return err == nil
}

// verifyPKCE checks code_verifier against the stored S256 challenge (RFC 7636 §4.6).
func verifyPKCE(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 || strings.Trim(verifier,
		"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~") != "" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:]) == challenge
}

// redirectURL appends params, state and iss (RFC 9207, on success and error) to the redirect URI.
func (s *Server) redirectURL(ar *authRequest, params url.Values) string {
	u, _ := url.Parse(ar.redirectURI) // validated when the client was registered
	q := u.Query()
	for k, v := range params {
		q[k] = v
	}
	if ar.state != "" {
		q.Set("state", ar.state)
	}
	q.Set("iss", s.issuer)
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *Server) errorURL(ar *authRequest, code, desc string) string {
	return s.redirectURL(ar, url.Values{"error": {code}, "error_description": {desc}})
}

var errorPage = template.Must(template.New("e").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8">` +
	`<title>Authorization error</title></head><body><h1>This connection request is invalid</h1><p>{{.}}</p>` +
	`<p>Return to the application and try again. You were not redirected for your safety.</p></body></html>`))

// handleAuthorize validates the request and sends the browser to the consent screen (SPA), or reports the
// error: locally for an unknown client or redirect URI, else by redirect.
func (s *Server) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	ar, err := s.parseAuthorize(r, r.URL.Query())
	var le *localError
	var re *redirectError
	var rl *rateLimitedError
	switch {
	case errors.As(err, &rl):
		w.Header().Set("Retry-After", retryAfter(rl.retryAfter))
		http.Error(w, "Too many connection requests from your network. Try again later.", http.StatusTooManyRequests)
	case errors.As(err, &le):
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusBadRequest)
		_ = errorPage.Execute(w, le.desc)
	case errors.As(err, &re):
		http.Redirect(w, r, s.errorURL(ar, re.code, re.desc), http.StatusFound) //nolint:gosec // G710: redirect_uri was matched against the client registration (authorizeRequest)
	case err != nil:
		s.d.Log.ErrorContext(r.Context(), "oauth authorize", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	default:
		http.Redirect(w, r, s.cfg.ConsentPath+"?"+r.URL.RawQuery, http.StatusFound) //nolint:gosec // G710: own relative consent path; the query is only re-read by it
	}
}

// session returns the browser-session principal, or false after writing 401 (login_required).
func (s *Server) session(w http.ResponseWriter, r *http.Request) (authz.Principal, bool) {
	if s.d.Session != nil {
		if p, err := s.d.Session(r); err == nil && p.Kind == authz.KindUser && p.Cred.Type == authz.CredSession {
			return p, true
		}
	}
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "login_required", "error_description": "log in to continue"})
	return authz.Principal{}, false
}

// writeRequestError answers a consent API call whose authorization request is invalid. ok is false if err was
// nil and nothing was written.
func (s *Server) writeRequestError(w http.ResponseWriter, r *http.Request, ar *authRequest, err error) bool {
	var le *localError
	var re *redirectError
	var rl *rateLimitedError
	switch {
	case err == nil:
		return false
	case errors.As(err, &rl):
		w.Header().Set("Retry-After", retryAfter(rl.retryAfter))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate_limited",
			"error_description": "too many connection requests from your network, try again later"})
	case errors.As(err, &le):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "error_description": le.desc})
	case errors.As(err, &re):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": re.code, "error_description": re.desc,
			"redirect_to": s.errorURL(ar, re.code, re.desc)})
	default:
		s.d.Log.ErrorContext(r.Context(), "oauth consent", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
	}
	return true
}

// ConsentClient describes the client on the consent screen (§7.4).
type ConsentClient struct {
	ClientID     string `json:"client_id"`
	Name         string `json:"name"`
	LogoURI      string `json:"logo_uri,omitempty"`
	ClientURI    string `json:"client_uri,omitempty"`
	Registration string `json:"registration"`            // cimd | dcr
	VerifiedHost string `json:"verified_host,omitempty"` // CIMD host, e.g. claude.ai; empty = unverified (DCR)
	RedirectHost string `json:"redirect_host"`           // host the code is sent to
	LoopbackOnly bool   `json:"localhost_only"`          // warn: only approve if you started this on this computer
}

// ConsentScope is a requested scope; Default says whether the box starts ticked.
type ConsentScope struct {
	Scope   authz.Permission `json:"scope"`
	Default bool             `json:"default"`
}

// ConsentOrg is an org the grant can be bound to, with the requested scopes the user can grant there.
type ConsentOrg struct {
	ID        uint32             `json:"id"`
	Name      string             `json:"name"`
	Available bool               `json:"available"`
	Reason    string             `json:"reason,omitempty"` // role, mfa_required, sso_required, reauth_required, mcp_disabled, client_not_allowed, no_scopes
	Scopes    []authz.Permission `json:"scopes"`
}

// ConsentDetails is the body of GET /oauth/authorize/details.
type ConsentDetails struct {
	Client          ConsentClient  `json:"client"`
	Resource        string         `json:"resource"`
	Scopes          []ConsentScope `json:"scopes"`
	Orgs            []ConsentOrg   `json:"orgs"`
	DurationsDays   []int          `json:"durations_days"`
	DefaultDuration int            `json:"default_duration_days"`
}

// handleDetails returns what the consent screen shows. Session only.
func (s *Server) handleDetails(w http.ResponseWriter, r *http.Request) {
	p, ok := s.session(w, r)
	if !ok {
		return
	}
	ar, err := s.parseAuthorize(r, r.URL.Query())
	if s.writeRequestError(w, r, ar, err) {
		return
	}
	orgs, err := s.consentOrgs(r, p, ar)
	if s.writeRequestError(w, r, ar, err) {
		return
	}
	d := ConsentDetails{Client: consentClient(ar), Resource: ar.resource, Orgs: orgs, DurationsDays: durations, DefaultDuration: 30}
	for _, sc := range ar.scopes {
		// Unticked: visitor data, writes and what only MCP may grant (members, audit: §6.5).
		d.Scopes = append(d.Scopes, ConsentScope{Scope: sc, Default: sc != authz.VisitsRead && !authz.Writes(sc) && authz.OAuthGrantable(sc)})
	}
	writeJSON(w, http.StatusOK, d)
}

func consentClient(ar *authRequest) ConsentClient {
	c := ConsentClient{ClientID: ar.client.ID, Name: ar.client.Name, LogoURI: ar.client.LogoURI, ClientURI: ar.client.ClientURI,
		Registration: ar.client.Registration, LoopbackOnly: true}
	if u, err := url.Parse(ar.redirectURI); err == nil {
		c.RedirectHost = u.Host
	}
	if ar.client.Registration == RegCIMD {
		if u, err := url.Parse(ar.client.ID); err == nil {
			c.VerifiedHost = u.Hostname()
		}
	}
	for _, ru := range ar.client.RedirectURIs {
		if u, err := url.Parse(ru); err != nil || !loopbackHost(u.Hostname()) {
			c.LoopbackOnly = false
		}
	}
	return c
}

// consentOrgs evaluates every org the user belongs to: mcp:connect, mcp_enabled, the client trust policy and
// the requested scopes the user holds there and the org policy allows (§3.3, §7.4).
func (s *Server) consentOrgs(r *http.Request, p authz.Principal, ar *authRequest) ([]ConsentOrg, error) {
	ids := make([]uint32, 0, len(p.Grants.Orgs))
	for id := range p.Grants.Orgs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var orgs []Org
	for _, id := range ids { // each in its own org scope (row-level security: the policies are tenant rows)
		o, err := s.d.Store.OAuthOrgs(authz.WithTenant(r.Context(), id), []uint32{id})
		if err != nil {
			return nil, err
		}
		orgs = append(orgs, o...)
	}
	out := make([]ConsentOrg, 0, len(orgs))
	for _, o := range orgs {
		co := ConsentOrg{ID: o.ID, Name: o.Name, Scopes: []authz.Permission{}}
		pol := p.Policies[o.ID]
		connect := authz.Decide(p, authz.MCPConnect, authz.Org(o.ID))
		switch {
		case !connect.Allowed():
			co.Reason = connectReason(connect)
		case !pol.MCPEnabled:
			co.Reason = "mcp_disabled"
		case o.ClientAllowlist && !(ar.client.Registration == RegCIMD && slices.Contains(o.AllowedHosts, hostOf(ar.client.ID))):
			co.Reason = "client_not_allowed"
		default:
			held := heldIn(p, o.ID)
			for _, sc := range ar.scopes {
				if grantable(held, pol, sc, ar.resource == s.mcp) {
					co.Scopes = append(co.Scopes, sc)
				}
			}
			if len(co.Scopes) == 0 {
				co.Reason = "no_scopes"
			}
		}
		co.Available = co.Reason == ""
		out = append(out, co)
	}
	return out, nil
}

// connectReason is why mcp:connect was refused, for the consent screen and the ID-JAG refusal: role (the role lacks
// it), or Decide's own reason (mfa_required, sso_required, reauth_required, policy_denied, …).
func connectReason(d authz.Decision) string {
	switch d.Reason {
	case "", authz.ReasonRole, authz.ReasonVisitorData:
		return "role"
	}
	return d.Reason
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// heldIn returns the permissions the user holds in org: the org role plus every site grant there.
func heldIn(p authz.Principal, org uint32) []authz.Permission {
	m := p.Grants.Orgs[org]
	held := m.Role.Permissions(m.VisitorData)
	for _, g := range p.Grants.Sites {
		if g.OrgID == org {
			held = append(held, g.Role.Permissions(g.VisitorData)...)
		}
	}
	return held
}

// grantable reports whether scope may be granted in an org: the user holds everything it implies, and the org's MCP
// scope ceiling covers it (visitor data and writes only where the owner allowed them, §3.4 step 5).
func grantable(held []authz.Permission, pol authz.OrgPolicy, scope authz.Permission, mcp bool) bool {
	ok := authz.OAuthGrantable(scope) || mcp && authz.OAuthGrantableMCP(scope)
	return ok && authz.HeldBy(held, scope) && authz.Covers(pol.MCPScopeCeiling, scope)
}

// Decision is the body of POST /oauth/authorize/decision.
type Decision struct {
	Request      string             `json:"request"` // the raw query string of the authorization request
	Approve      bool               `json:"approve"`
	OrgID        uint32             `json:"org_id"`
	Scopes       []authz.Permission `json:"scopes"`
	SiteIDs      []uint32           `json:"site_ids"` // null = all sites I can access
	DurationDays int                `json:"duration_days"`
	Toolsets     []string           `json:"toolsets"` // MCP toolsets the app may use; empty = all (authz.Restrictions)
}

// handleDecision records the user's decision and answers {"redirect_to": ...} with a code or an error for the
// client. Session only; CSRF-protected by Mount (cross-origin requests are rejected).
func (s *Server) handleDecision(w http.ResponseWriter, r *http.Request) {
	p, ok := s.session(w, r)
	if !ok {
		return
	}
	var d Decision
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&d); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "error_description": "invalid JSON body"})
		return
	}
	q, err := url.ParseQuery(d.Request)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request", "error_description": "invalid request"})
		return
	}
	ar, err := s.parseAuthorize(r, q)
	if s.writeRequestError(w, r, ar, err) {
		return
	}
	ev := audit.Event{OrgID: d.OrgID, ActorID: p.UserID, TargetType: "oauth_client", TargetID: ar.client.ID,
		Details: map[string]any{"client_id": ar.client.ID, "resource": ar.resource, "requested": ar.scopes}}
	if !d.Approve {
		ev.Action = "oauth.consent_denied"
		s.audit(r.Context(), r, ev)
		writeJSON(w, http.StatusOK, map[string]string{"redirect_to": s.errorURL(ar, "access_denied", "the user denied the request")})
		return
	}
	code, c, msg, err := s.consent(r, p, ar, d)
	if err != nil {
		s.writeRequestError(w, r, ar, err)
		return
	}
	if msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_decision", "error_description": msg})
		return
	}
	ev.Action, ev.Details["granted"], ev.Details["site_ids"] = "oauth.consent_granted", c.Scopes, c.SiteIDs
	if len(c.Restrictions.Toolsets) > 0 {
		ev.Details["toolsets"] = c.Restrictions.Toolsets
	}
	s.audit(r.Context(), r, ev)
	writeJSON(w, http.StatusOK, map[string]string{"redirect_to": s.redirectURL(ar, url.Values{"code": {code}})})
}

// consent validates the user's choices and stores a code. msg != "" is a bad choice (the UI offered something
// it should not have); err is a store failure.
func (s *Server) consent(r *http.Request, p authz.Principal, ar *authRequest, d Decision) (string, Code, string, error) {
	orgs, err := s.consentOrgs(r, p, ar)
	if err != nil {
		return "", Code{}, "", err
	}
	i := slices.IndexFunc(orgs, func(o ConsentOrg) bool { return o.ID == d.OrgID })
	if i < 0 {
		return "", Code{}, "this organisation cannot be connected", nil
	}
	if !orgs[i].Available {
		return "", Code{}, "this organisation cannot be connected (" + orgs[i].Reason + ")", nil
	}
	if len(d.Scopes) == 0 {
		return "", Code{}, "select at least one permission", nil
	}
	scopes := []authz.Permission{}
	for _, sc := range d.Scopes {
		if !slices.Contains(orgs[i].Scopes, sc) {
			return "", Code{}, "permission " + string(sc) + " was not requested or cannot be granted", nil
		}
		if !slices.Contains(scopes, sc) {
			scopes = append(scopes, sc)
		}
	}
	if d.DurationDays == 0 {
		d.DurationDays = 30
	}
	if !slices.Contains(durations, d.DurationDays) {
		return "", Code{}, "duration must be 1 or 30 days", nil
	}
	restr := authz.Restrictions{Toolsets: d.Toolsets}
	if ar.readOnly { // /mcp/readonly is the same audience as /mcp: the grant, not only the endpoint, is read-only
		restr.WriteMode = authz.WriteRead
	}
	if err := restr.Validate(); err != nil {
		return "", Code{}, err.Error(), nil
	}
	if d.SiteIDs != nil {
		if len(d.SiteIDs) == 0 {
			return "", Code{}, "select at least one site", nil
		}
		ss, err := s.d.Store.SitesByIDs(r.Context(), d.SiteIDs)
		if err != nil {
			return "", Code{}, "", err
		}
		for _, id := range d.SiteIDs {
			j := slices.IndexFunc(ss, func(st sites.Site) bool { return st.ID == id })
			if j < 0 || ss[j].OrgID != d.OrgID ||
				!authz.Decide(p, authz.SitesRead, authz.Site(d.OrgID, id, ss[j].VisitorLogEnabled)).Allowed() {
				return "", Code{}, "site not found", nil
			}
		}
	}
	code := rand.Text() + rand.Text() // 2 × 128 bits
	c := Code{
		Hash: sha(code), ClientID: ar.client.ID, UserID: p.UserID, OrgID: d.OrgID, RedirectURI: ar.redirectURI,
		CodeChallenge: ar.challenge, Resource: ar.resource, Scopes: scopes, SiteIDs: d.SiteIDs,
		RefreshDays: d.DurationDays, ExpiresAt: s.now().Add(CodeTTL), Restrictions: restr,
		// IAM-5: an SSO session's IdP-asserted MFA in this org carries over to the grant, as for ID-JAG grants.
		AALFromIdP: idpMFAIn(p, d.OrgID),
	}
	// The org the user chose (validated above): row-level security on oauth_codes (migration 00047).
	if err := s.d.Store.CreateOAuthCode(authz.WithTenant(r.Context(), d.OrgID), c); err != nil {
		return "", Code{}, "", err
	}
	return code, c, "", nil
}

func sha(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// idpMFAIn reports whether p's two-step verification came from org's identity provider (an SSO session's AAL 2 that
// counts only in that org, authz.Principal.MFAOrgID): a grant consented to with it keeps it in that org.
func idpMFAIn(p authz.Principal, org uint32) bool { return p.MFAOrgID == org && p.AAL >= 2 }
