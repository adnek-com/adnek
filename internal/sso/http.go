package sso

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/clip"
	"github.com/adnek-com/adnek/internal/iam"
)

// stateCookie carries the sealed login state; SameSite=Lax so it comes back on the IdP's top-level redirect.
const stateCookie = "__Host-adnek_sso"

// sessionCookie is auth.CookieName (internal/auth imports iam; repeating the name avoids nothing worse).
const sessionCookie = "__Host-adnek_session"

// Mount registers the browser endpoints (plain redirects, not JSON):
//
//	GET /api/v1/auth/sso/start?email=…&return_to=/path   home realm discovery by the email's verified domain
//	GET /api/v1/auth/sso/start?reauth=1&return_to=…      step-up or "SSO required": the session user's domain
//	GET /api/v1/auth/sso/start?test=1&org=N              an owner tests the org's connection
//	GET /api/v1/auth/sso/callback                        the OIDC redirect URI registered at the IdP
//	GET /api/v1/auth/sso/saml/{org}/metadata             SAML SP metadata (its URL is the SP entityID)
//	POST /api/v1/auth/sso/saml/{org}/acs                 SAML assertion consumer service (HTTP-POST binding)
func (s *Service) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET "+StartPath, s.handleStart)
	mux.HandleFunc("GET "+CallbackPath, s.handleCallback)
	mux.HandleFunc("GET "+samlPrefix+"{org}/metadata", s.handleSAMLMetadata)
	mux.HandleFunc("POST "+samlPrefix+"{org}/acs", s.handleACS)
}

// safeReturn allows same-origin paths only (no open redirect). Browsers drop tabs and line breaks from URLs and read
// a backslash as a slash, so "/\t/evil.example" or "/\evil.example" would leave the origin: control characters and
// backslashes are refused anywhere, in the raw value and in its decoded path (a router may decode "/%2F%2Fx" to
// "//x"), and the value must parse without scheme or host. web/src/lib/auth.ts safeRedirect applies the same rules.
func safeReturn(v string) string {
	if len(v) > 2048 || !strings.HasPrefix(v, "/") {
		return ""
	}
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return ""
	}
	for _, s := range []string{v, u.Path} {
		if strings.HasPrefix(s, "//") || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '\\' }) {
			return ""
		}
	}
	return v
}

func loginError(code string) string { return "/login?sso_error=" + url.QueryEscape(code) }

func testResult(q url.Values) string { return "/settings/sso?" + q.Encode() }

func (s *Service) principal(r *http.Request) (authz.Principal, iam.Session, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return authz.Principal{}, iam.Session{}, false
	}
	p, sess, err := s.users.AuthenticateSession(r.Context(), c.Value)
	if err != nil {
		return authz.Principal{}, iam.Session{}, false
	}
	return p, sess, true
}

func (s *Service) handleStart(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	ret := safeReturn(q.Get("return_to"))
	mode := modeLogin
	var (
		c   Connection
		err error
	)
	// The signed-in user travels in the sealed state: the SAML ACS is a cross-site POST without the SameSite=Lax
	// session cookie, so the callback cannot read it there (IAM-3 linking, the test's audit actor).
	p, _, ok := s.principal(r)
	switch {
	case q.Get("test") != "":
		mode = modeTest
		org, perr := strconv.ParseUint(q.Get("org"), 10, 32)
		// Owners only; a stale sign-in is fine here (nothing changes), so step-up is not demanded.
		if d := authz.Decide(p, authz.SecurityManage, authz.Org(uint32(org))); !ok || perr != nil ||
			(!d.Allowed() && d.Outcome != authz.ReauthRequired) {
			http.NotFound(w, r)
			return
		}
		c, err = s.store.SSOConnection(ctx, uint32(org))
		if err != nil {
			http.Redirect(w, r, testResult(url.Values{"sso_test": {"config"}}), http.StatusFound)
			return
		}
	case q.Get("email") != "":
		c, err = s.connectionForEmail(ctx, q.Get("email"))
	default: // a signed-in user: the session's own email decides
		if q.Get("reauth") != "" {
			mode = modeReauth
		}
		if !ok {
			http.Redirect(w, r, loginError("unavailable"), http.StatusFound)
			return
		}
		var u iam.User
		if u, err = s.users.User(ctx, p.UserID); err == nil {
			c, err = s.connectionForEmail(ctx, u.Email)
		}
	}
	if err != nil {
		if !errors.Is(err, iam.ErrNotFound) {
			slog.ErrorContext(ctx, "sso start", "err", err)
		}
		http.Redirect(w, r, loginError("unavailable"), http.StatusFound)
		return
	}
	begin := s.begin
	if c.Type == TypeSAML {
		begin = s.beginSAML
	}
	authURL, state, err := begin(ctx, c, mode, ret, p.UserID)
	if err != nil {
		s.audit(ctx, r, audit.Event{OrgID: c.OrgID, Action: "sso.login", Outcome: audit.Failure,
			TargetType: "sso_connection", TargetID: strconv.FormatInt(c.ID, 10), Details: map[string]any{"reason": "config", "error": idpError(err)}})
		if mode == modeTest {
			http.Redirect(w, r, testResult(url.Values{"sso_test": {"config"}, "detail": {idpError(err)}}), http.StatusFound)
			return
		}
		http.Redirect(w, r, loginError("config"), http.StatusFound)
		return
	}
	if c.Type == TypeSAML {
		setSAMLState(w, state, int(stateTTL.Seconds()))
	} else {
		http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: state, Path: "/", MaxAge: int(stateTTL.Seconds()),
			Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Service) handleCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: "", Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	ck, err := r.Cookie(stateCookie)
	if err != nil {
		http.Redirect(w, r, loginError("state"), http.StatusFound)
		return
	}
	st, ok := s.openState(ck.Value, q.Get("state"))
	if !ok {
		http.Redirect(w, r, loginError("state"), http.StatusFound)
		return
	}
	c, err := s.store.SSOConnectionByID(ctx, st.Conn)
	if err != nil || c.Type != TypeOIDC || (!c.Enabled && st.Mode != modeTest) {
		http.Redirect(w, r, loginError("unavailable"), http.StatusFound)
		return
	}
	var id Identity
	if e := q.Get("error"); e != "" {
		err = fail("idp", errors.New(clip.Bytes(e+": "+q.Get("error_description"), 300)))
	} else {
		id, err = s.exchange(ctx, c, st, q.Get("code"))
	}
	s.complete(w, r, c, st, id, err)
}

// complete finishes a verified (or failed) IdP round trip of either protocol: the two-step rule of the connection,
// then the test result, or the sign-in and the redirect back.
func (s *Service) complete(w http.ResponseWriter, r *http.Request, c Connection, st loginState, id Identity, err error) {
	r = r.WithContext(authz.WithTenant(r.Context(), c.OrgID)) // row-level security: the connection's org only
	ctx := r.Context()
	if err == nil {
		err = applyMFA(c, &id)
	}
	if err == nil && st.Mode != modeTest {
		err = freshAuth(st.Mode, &id, time.Now())
	}
	if st.Mode == modeTest {
		s.finishTest(w, r, c, st.User, id, err)
		return
	}
	if err == nil {
		err = s.signIn(ctx, w, r, c, st.User, id)
	}
	if err != nil {
		code := "config"
		var ec *errCode
		if errors.As(err, &ec) {
			code = ec.code
		} else {
			slog.ErrorContext(ctx, "sso sign-in", "err", err)
		}
		s.audit(ctx, r, audit.Event{OrgID: c.OrgID, Action: "sso.login", Outcome: audit.Failure, ActorLabel: id.Email,
			TargetType: "sso_connection", TargetID: strconv.FormatInt(c.ID, 10), Details: map[string]any{"reason": code, "error": clip.Bytes(err.Error(), 300)}})
		http.Redirect(w, r, loginError(code), http.StatusFound)
		return
	}
	ret := safeReturn(st.Return)
	if ret == "" {
		ret = "/"
	}
	http.Redirect(w, r, ret, http.StatusFound)
}

// freshAuth (SEC-09): a step-up needs the IdP's statement of a sign-in within authz.StepUpMaxAge (OIDC
// auth_time, SAML AuthnInstant); an IdP that ignores prompt=login/max_age=0 or ForceAuthn and omits it fails with
// "stale". A plain sign-in without that statement gets a session that is already too old for step-up, so the first
// sensitive operation sends the user through a forced IdP sign-in.
func freshAuth(mode string, id *Identity, now time.Time) error {
	if !id.AuthTime.IsZero() && now.Sub(id.AuthTime) <= authz.StepUpMaxAge {
		return nil
	}
	if mode == modeReauth {
		return fail("stale", nil)
	}
	if id.AuthTime.IsZero() {
		id.AuthTime = now.Add(-authz.StepUpMaxAge - time.Second)
	}
	return nil
}

func (s *Service) finishTest(w http.ResponseWriter, r *http.Request, c Connection, tester int64, id Identity, err error) {
	q := url.Values{}
	ev := audit.Event{OrgID: c.OrgID, Action: "sso.tested", TargetType: "sso_connection", TargetID: strconv.FormatInt(c.ID, 10),
		ActorLabel: id.Email}
	if tester != 0 {
		ev.ActorType, ev.ActorID = audit.ActorUser, tester
	}
	if err != nil {
		code := "config"
		var ec *errCode
		if errors.As(err, &ec) {
			code = ec.code
		}
		q.Set("sso_test", code)
		q.Set("detail", clip.Bytes(err.Error(), 200))
		ev.Outcome, ev.Details = audit.Failure, map[string]any{"reason": code, "error": clip.Bytes(err.Error(), 300)}
	} else {
		role := mappedRole(c.RoleMapping, id.Groups)
		if role == "" {
			role = c.DefaultRole
		}
		q.Set("sso_test", "ok")
		q.Set("email", id.Email)
		q.Set("role", string(role))
		q.Set("groups", strconv.Itoa(len(id.Groups)))
		q.Set("aal", strconv.Itoa(int(id.AAL)))
		q.Set("mfa", id.MFA)
		ev.Details = map[string]any{"groups": len(id.Groups), "role": string(role), "aal": id.AAL, "mfa": id.MFA}
	}
	s.audit(r.Context(), r, ev)
	http.Redirect(w, r, testResult(q), http.StatusFound)
}

// signIn resolves the IdP identity to a user and membership (linking, JIT, role mapping) and sets the session.
//
// Rules: the email domain must be in the connection's allowed domains (if any); a known identity
// (connection, sub) signs in its user if the user's own email domain is still verified by the connection's org;
// otherwise the email's domain must be verified by the connection's org, and
// then an existing user with that email is linked (only if the address is verified), or (JIT) a new verified user is
// created. A missing membership
// is added with the mapped or default role when JIT is on. With group mappings the role follows the IdP on every
// sign-in, except for owners.
func (s *Service) signIn(ctx context.Context, w http.ResponseWriter, r *http.Request, c Connection, signedIn int64, id Identity) error {
	domain := emailDomain(id.Email)
	if len(c.AllowedDomains) > 0 && !slices.Contains(c.AllowedDomains, domain) {
		return fail("domain", nil)
	}
	domainOK, err := s.domainVerified(ctx, domain, c.OrgID)
	if err != nil {
		return err
	}
	var u iam.User
	uid, err := s.store.IdentityUser(ctx, c.ID, id.Subject)
	switch {
	case err == nil:
		if u, err = s.users.User(ctx, uid); err != nil {
			return err
		}
		// Links outlive IdP changes (issuer, OIDC↔SAML) and domain deletions. Requiring the account's domain to be
		// verified by the org still keeps a reconfigured IdP to the accounts it could link by email anyway.
		if ud := emailDomain(u.Email); ud != domain {
			ok, err := s.domainVerified(ctx, ud, c.OrgID)
			if err != nil {
				return err
			}
			if !ok {
				return fail("domain", nil)
			}
		} else if !domainOK {
			return fail("domain", nil)
		}
	case !errors.Is(err, iam.ErrNotFound):
		return err
	case !domainOK:
		return fail("domain", nil)
	default:
		u, err = s.users.UserByEmail(ctx, id.Email)
		created := false
		if errors.Is(err, iam.ErrNotFound) {
			if !c.JITEnabled {
				return fail("no_account", nil)
			}
			u, err = s.users.CreateUser(ctx, iam.NewUser{Email: id.Email, Name: id.Name, Verified: true})
			created = err == nil
			if errors.Is(err, iam.ErrConflict) { // created concurrently
				u, err = s.users.UserByEmail(ctx, id.Email)
			}
			if err == nil {
				s.audit(ctx, r, audit.Event{OrgID: c.OrgID, ActorType: audit.ActorSystem, ActorLabel: "sso", Action: "user.created",
					TargetType: "user", TargetID: strconv.FormatInt(u.ID, 10), Details: map[string]any{"via": "sso_jit"}})
			}
		}
		if err != nil {
			return err
		}
		// SEC-01: never link an IdP identity to an account whose address was not proven (a copied-link invitation or
		// a self-made account): whoever set its password could be someone else, and the link would hand them the
		// victim's SSO identity and memberships. The owner of the address confirms it first (signed in, "verify
		// email"), then SSO links.
		if u.EmailVerifiedAt == nil {
			return fail("unverified_account", nil)
		}
		// IAM-3: an existing account with its own second factor or memberships in other orgs is linked only from a
		// browser signed in as it. Otherwise this org's IdP (it vouches for the mailbox, not the account) would get an
		// account-wide session past the user's own MFA and into orgs that never trusted this IdP.
		if !created {
			if ok, err := s.mayLinkByEmail(ctx, u, c.OrgID, signedIn); err != nil {
				return err
			} else if !ok {
				return fail("link_required", nil)
			}
		}
	}
	if u.Status != "active" {
		return fail("disabled", nil)
	}
	mapped := mappedRole(c.RoleMapping, id.Groups)
	if len(c.RoleMapping) > 0 && mapped == "" {
		mapped = c.DefaultRole
	}
	lw := LoginWrite{ConnectionID: c.ID, OrgID: c.OrgID, Subject: id.Subject, UserID: u.ID, SetRole: mapped}
	m, err := s.store.Membership(ctx, c.OrgID, u.ID)
	switch {
	case errors.Is(err, iam.ErrNotFound):
		if !c.JITEnabled || !domainOK {
			return fail("no_account", nil)
		}
		lw.JoinRole = c.DefaultRole
		if mapped != "" {
			lw.JoinRole = mapped
		}
	case err != nil:
		return err
	case m.Role == authz.RoleOwner || m.Role == mapped:
		lw.SetRole = ""
	}
	var agents iam.AgentChanges // a mapped role change can suspend or resume the agents the member supervises
	if lw.SetRole != "" && lw.JoinRole == "" {
		if agents, err = s.users.WatchAgents(ctx, u.ID); err != nil {
			slog.ErrorContext(ctx, "sso: agent suspensions", "err", err) // the sign-in goes on; the audit lacks them
		}
	}
	role, joined, err := s.store.RecordSSOLogin(ctx, lw)
	if err != nil {
		return err
	}
	actor := audit.Event{OrgID: c.OrgID, ActorType: audit.ActorUser, ActorID: u.ID, ActorLabel: u.Email,
		TargetType: "user", TargetID: strconv.FormatInt(u.ID, 10)}
	switch {
	case joined:
		e := actor
		e.Action, e.Details = "member.joined", map[string]any{"via": "sso_jit", "role": string(role)}
		s.audit(ctx, r, e)
	case lw.SetRole != "":
		e := actor
		e.Action, e.Details = "member.role_changed", map[string]any{"via": "sso_group_mapping", "from": string(m.Role), "to": string(role)}
		s.audit(ctx, r, e)
		s.auditAgents(ctx, r, actor, agents)
	}
	// Signing in replaces the browser's current session (step-up rotates, no fixation).
	if _, old, ok := s.principal(r); ok {
		_ = s.users.Logout(ctx, old.ID)
	}
	var cl iam.Client
	if s.cfg.Client != nil {
		cl = s.cfg.Client(r)
	}
	ns, err := s.users.StartSSOSession(ctx, u.ID, c.ID, id.AAL, id.AuthTime, id.MFA, cl)
	if err != nil {
		return err
	}
	e := actor
	e.Action, e.CredentialType, e.CredentialID = "sso.login", string(authz.CredSession), ns.Session.ID
	e.TargetType, e.TargetID = "sso_connection", strconv.FormatInt(c.ID, 10)
	e.Details = map[string]any{"aal": id.AAL, "mfa": id.MFA, "mfa_trust": c.MFATrust, "type": c.Type}
	s.audit(ctx, r, e)
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: ns.Cookie, Path: "/", Expires: ns.Session.ExpiresAt,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	return nil
}

// auditAgents audits the agents a mapped role change suspended or resumed (w from before it), each in its own org.
func (s *Service) auditAgents(ctx context.Context, r *http.Request, actor audit.Event, w iam.AgentChanges) {
	if w == nil {
		return
	}
	changes, err := w(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "sso: agent suspensions", "err", err)
		return
	}
	for _, c := range changes {
		e := actor
		e.OrgID, e.TargetType, e.TargetID, e.Action = c.OrgID, "service_account", strconv.FormatInt(c.Agent.ID, 10), "service_account.resumed"
		if c.Suspended {
			e.Action = "service_account.suspended"
		}
		e.Details = map[string]any{"reason": "member_role_changed", "via": "sso_group_mapping", "supervisor_user_id": c.Agent.SupervisorUserID}
		s.audit(authz.WithTenant(ctx, c.OrgID), r, e)
	}
}

// mayLinkByEmail reports whether an IdP identity may be linked to the existing account u by its email address: when
// the sign-in started in a browser signed in as u (signedIn, the user links it themselves), or when the account has
// no second factor of its own, is no instance administrator and belongs to no org but orgID.
func (s *Service) mayLinkByEmail(ctx context.Context, u iam.User, orgID uint32, signedIn int64) (bool, error) {
	if signedIn != 0 && signedIn == u.ID {
		return true, nil
	}
	if u.HasSecondFactor() || u.IsInstanceAdmin {
		return false, nil
	}
	g, _, err := s.store.UserGrants(ctx, u.ID)
	if err != nil {
		return false, err
	}
	for org := range g.Orgs {
		if org != orgID {
			return false, nil
		}
	}
	return true, nil
}
