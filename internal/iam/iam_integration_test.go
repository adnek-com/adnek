//go:build integration

package iam_test

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

const (
	rpID     = "adnek.test"
	rpOrigin = "https://adnek.test"
	password = "correct horse battery staple"
)

var client = iam.Client{IP: netip.MustParseAddr("203.0.113.9"), UserAgent: "Firefox / Linux"}

type env struct {
	ctx context.Context
	db  *postgres.DB
	svc *iam.Service
	org uint32
	sid uint32 // site of org
}

var seq atomic.Int64

func email(prefix string) string { return fmt.Sprintf("%s%d@example.com", prefix, seq.Add(1)) }

func setup(t *testing.T) env {
	t.Helper()
	ctx := authz.System(t.Context()) // seeding and checks act as the operator (every org, row-level security)
	ctr, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("adnek"), tcpostgres.WithUsername("adnek"), tcpostgres.WithPassword("adnek"),
		tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	url, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	svc, err := iam.New(db, iam.Config{SecretKey: bytes.Repeat([]byte{1}, 32), RPID: rpID, RPOrigins: []string{rpOrigin}})
	if err != nil {
		t.Fatal(err)
	}
	e := env{ctx: ctx, db: db, svc: svc}
	e.org, e.sid = e.newOrg(t)
	return e
}

func (e env) newOrg(t *testing.T) (uint32, uint32) {
	t.Helper()
	o, err := e.db.CreateOrg(e.ctx, "Org")
	if err != nil {
		t.Fatal(err)
	}
	s, err := e.db.CreateSite(e.ctx, o.ID, "Site", "example.com", "", "")
	if err != nil {
		t.Fatal(err)
	}
	return o.ID, s.ID
}

var system = authz.Principal{Kind: authz.KindSystem}

// member creates a verified user with a password and adds it to org with role.
func (e env) member(t *testing.T, org uint32, role authz.OrgRole) iam.User {
	t.Helper()
	u, err := e.svc.CreateUser(e.ctx, iam.NewUser{Email: email(string(role)), Password: password, Verified: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AddMember(e.ctx, system, org, u.ID, authz.Membership{Role: role}); err != nil {
		t.Fatal(err)
	}
	return u
}

func (e env) login(t *testing.T, u iam.User) (authz.Principal, iam.Session) {
	t.Helper()
	res, err := e.svc.LoginPassword(e.ctx, u.Email, password, client, "")
	if err != nil || res.Session == nil {
		t.Fatalf("login = %+v, %v", res, err)
	}
	p, s, err := e.svc.AuthenticateSession(e.ctx, res.Session.Cookie)
	if err != nil {
		t.Fatal(err)
	}
	return p, s
}

func (e env) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.db.Pool.Exec(e.ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

func totpNow(t *testing.T, secret string, offset int64) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	return iam.TOTPCode(key, time.Now().Unix()/30+offset)
}

func TestIntegration(t *testing.T) {
	e := setup(t)

	t.Run("session lifecycle", func(t *testing.T) {
		u := e.member(t, e.org, authz.RoleViewer)
		if _, err := e.svc.CreateUser(e.ctx, iam.NewUser{Email: strings.ToUpper(u.Email)}); !errors.Is(err, iam.ErrConflict) {
			t.Errorf("duplicate email = %v", err)
		}
		res, err := e.svc.LoginPassword(e.ctx, u.Email, password, client, "")
		if err != nil || res.Session == nil || res.AttemptToken != "" {
			t.Fatalf("login = %+v, %v", res, err)
		}
		cookie := res.Session.Cookie
		p, s, err := e.svc.AuthenticateSession(e.ctx, cookie)
		if err != nil || p.Kind != authz.KindUser || p.Cred.Type != authz.CredSession || p.AAL != 1 || s.IPPrefix != "203.0.113.0/24" {
			t.Fatalf("authenticate = %+v %+v %v", p, s, err)
		}
		if !authz.Decide(p, authz.StatsRead, authz.Site(e.org, e.sid, true)).Allowed() {
			t.Error("viewer cannot read stats")
		}
		if err := e.svc.TouchOrg(e.ctx, s.ID, e.org); err != nil {
			t.Fatal(err)
		}
		if p, _, _ = e.svc.AuthenticateSession(e.ctx, cookie); p.OrgActivity[e.org].IsZero() {
			t.Error("org activity not loaded")
		}

		// Rotation (step-up): old cookie dies, new one carries a fresh auth_time.
		e.exec(t, `UPDATE sessions SET auth_time = now() - interval '1 hour' WHERE id = $1`, s.ID)
		_, s, _ = e.svc.AuthenticateSession(e.ctx, cookie)
		ns, err := e.svc.RotateSession(e.ctx, s, 1, true, client)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.svc.AuthenticateSession(e.ctx, cookie); !errors.Is(err, iam.ErrUnauthenticated) {
			t.Errorf("old session after rotation = %v", err)
		}
		p2, s2, err := e.svc.AuthenticateSession(e.ctx, ns.Cookie)
		if err != nil || time.Since(p2.AuthTime) > time.Minute || !s2.ExpiresAt.Equal(s.ExpiresAt) {
			t.Errorf("rotated = %+v, %v", s2, err)
		}

		// Idle and absolute timeouts, logout.
		e.exec(t, `UPDATE sessions SET last_seen_at = now() - interval '25 hours' WHERE id = $1`, s2.ID)
		if _, _, err := e.svc.AuthenticateSession(e.ctx, ns.Cookie); !errors.Is(err, iam.ErrUnauthenticated) {
			t.Errorf("idle session = %v", err)
		}
		_, s3 := e.login(t, u)
		e.exec(t, `UPDATE sessions SET expires_at = now() - interval '1 second' WHERE id = $1`, s3.ID)
		_, s4 := e.login(t, u)
		if err := e.svc.Logout(e.ctx, s4.ID); err != nil {
			t.Fatal(err)
		}
		for _, c := range []string{"", "nonsense"} {
			if _, _, err := e.svc.AuthenticateSession(e.ctx, c); !errors.Is(err, iam.ErrUnauthenticated) {
				t.Errorf("%q = %v", c, err)
			}
		}
		var live int
		_ = e.db.Pool.QueryRow(e.ctx, `SELECT count(*) FROM sessions WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > now()
			AND last_seen_at > now() - interval '24 hours'`, u.ID).Scan(&live)
		if live != 0 {
			t.Errorf("%d live sessions left", live)
		}
	})

	t.Run("password brute force", func(t *testing.T) {
		u := e.member(t, e.org, authz.RoleViewer)
		if _, err := e.svc.LoginPassword(e.ctx, "nobody@example.com", password, client, ""); !errors.Is(err, iam.ErrInvalidCredentials) {
			t.Errorf("unknown email = %v", err)
		}
		for range 5 {
			if _, err := e.svc.LoginPassword(e.ctx, u.Email, "wrong password, long enough", client, ""); !errors.Is(err, iam.ErrInvalidCredentials) {
				t.Fatalf("wrong password = %v", err)
			}
		}
		var rl *iam.RateLimitError
		if _, err := e.svc.LoginPassword(e.ctx, u.Email, password, client, ""); !errors.As(err, &rl) || rl.RetryAfter <= 0 {
			t.Errorf("6th attempt = %v", err)
		}
		// Failures from the attacker's address never lock the owner out: the right password from another address
		// (here an IPv6 /64) signs in, also for step-up.
		owner := iam.Client{IP: netip.MustParseAddr("2001:db8:1:2::7"), UserAgent: client.UserAgent}
		res, err := e.svc.LoginPassword(e.ctx, u.Email, password, owner, "")
		if err != nil || res.Session == nil {
			t.Fatalf("owner from another address = %+v, %v; want signed in", res, err)
		}
		if _, err := e.svc.ReauthPassword(e.ctx, res.Session.Session, password, "", owner); err != nil {
			t.Errorf("owner step-up from another address = %v", err)
		}
		// The 10th failure within an hour (after the 15-minute block) asks the caller to email the owner (§5.6).
		later := time.Now().Add(16 * time.Minute)
		e.svc.SetNow(func() time.Time { return later })
		defer e.svc.SetNow(time.Now)
		for i := 6; i <= iam.AlertPasswordFailures; i++ {
			_, err := e.svc.LoginPassword(e.ctx, u.Email, "wrong password, long enough", client, "")
			var alert *iam.AlertError
			if got := errors.As(err, &alert); got != (i == iam.AlertPasswordFailures) || !errors.Is(err, iam.ErrInvalidCredentials) {
				t.Fatalf("failure %d = %v; alert %v", i, err, got)
			}
			if alert != nil && (alert.UserID != u.ID || alert.SecondFactor) {
				t.Errorf("alert = %+v", alert)
			}
		}
	})

	t.Run("distributed guessing needs a proof of work, never a lockout", func(t *testing.T) {
		u := e.member(t, e.org, authz.RoleViewer)
		from := func(i int) iam.Client { return iam.Client{IP: netip.AddrFrom4([4]byte{198, 18, 0, byte(i)})} }
		for i := range iam.PoWFreeFailures { // one guess per address: the per-address limits never trigger
			if _, err := e.svc.LoginPassword(e.ctx, u.Email, "wrong password, long enough", from(i), ""); !errors.Is(err, iam.ErrInvalidCredentials) {
				t.Fatalf("guess %d = %v", i, err)
			}
		}
		var pw *iam.PoWRequiredError
		if _, err := e.svc.LoginPassword(e.ctx, u.Email, password, from(100), ""); !errors.As(err, &pw) {
			t.Fatalf("without proof of work = %v; want pow_required", err)
		}
		if _, err := e.svc.LoginPassword(e.ctx, u.Email, "wrong password, long enough", from(101), iam.SolvePoW(pw)); !errors.Is(err, iam.ErrInvalidCredentials) {
			t.Fatalf("solved guess = %v; want the password checked", err)
		}
		// The owner solves one as well and signs in; that resets the counter.
		_, err := e.svc.LoginPassword(e.ctx, u.Email, password, from(102), "")
		if !errors.As(err, &pw) || pw.Bits < 15 {
			t.Fatalf("owner without proof of work = %v", err)
		}
		res, err := e.svc.LoginPassword(e.ctx, u.Email, password, from(102), iam.SolvePoW(pw))
		if err != nil || res.Session == nil {
			t.Fatalf("owner with proof of work = %+v, %v", res, err)
		}
		if _, err := e.svc.LoginPassword(e.ctx, u.Email, "wrong password, long enough", from(103), ""); !errors.Is(err, iam.ErrInvalidCredentials) {
			t.Errorf("after the reset = %v; want no proof of work", err)
		}
	})

	t.Run("totp second factor and recovery codes", func(t *testing.T) {
		u := e.member(t, e.org, authz.RoleAnalyst)
		secret, uri, err := e.svc.BeginTOTP(u)
		if err != nil || !strings.Contains(uri, secret) {
			t.Fatal(err)
		}
		if err := e.svc.ConfirmTOTP(e.ctx, u.ID, secret, totpNow(t, secret, 5)); !errors.Is(err, iam.ErrInvalidCredentials) {
			t.Errorf("bad confirm code = %v", err)
		}
		enrolCode := totpNow(t, secret, 0)
		if err := e.svc.ConfirmTOTP(e.ctx, u.ID, secret, enrolCode); err != nil {
			t.Fatal(err)
		}
		codes, err := e.svc.RegenerateRecoveryCodes(e.ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}

		// No session before the second factor.
		res, err := e.svc.LoginPassword(e.ctx, u.Email, password, client, "")
		if err != nil || res.Session != nil || res.AttemptToken == "" || !strings.Contains(strings.Join(res.Methods, ","), "totp") {
			t.Fatalf("password step = %+v, %v", res, err)
		}
		if _, _, err := e.svc.AuthenticateSession(e.ctx, res.AttemptToken); !errors.Is(err, iam.ErrUnauthenticated) {
			t.Error("attempt token works as a session")
		}
		// Replay: the step used for enrolment cannot log in.
		if _, err := e.svc.LoginTOTP(e.ctx, res.AttemptToken, enrolCode, client); !errors.Is(err, iam.ErrInvalidCredentials) {
			t.Errorf("replayed code = %v", err)
		}
		ns, err := e.svc.LoginTOTP(e.ctx, res.AttemptToken, totpNow(t, secret, 1), client)
		if err != nil || ns.Session.AAL != 2 {
			t.Fatalf("totp login = %+v, %v", ns, err)
		}
		if _, err := e.svc.LoginTOTP(e.ctx, res.AttemptToken, totpNow(t, secret, 1), client); !errors.Is(err, iam.ErrUnauthenticated) {
			t.Errorf("attempt reused = %v", err)
		}

		// Recovery code: single use; other sessions are signed out.
		res, _ = e.svc.LoginPassword(e.ctx, u.Email, password, client, "")
		rs, err := e.svc.LoginRecoveryCode(e.ctx, res.AttemptToken, strings.ToLower(codes[0]), client)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.svc.AuthenticateSession(e.ctx, ns.Cookie); !errors.Is(err, iam.ErrUnauthenticated) {
			t.Error("recovery code login kept other sessions")
		}
		if _, _, err := e.svc.AuthenticateSession(e.ctx, rs.Cookie); err != nil {
			t.Error(err)
		}
		res, _ = e.svc.LoginPassword(e.ctx, u.Email, password, client, "")
		if _, err := e.svc.LoginRecoveryCode(e.ctx, res.AttemptToken, codes[0], client); !errors.Is(err, iam.ErrInvalidCredentials) {
			t.Errorf("reused recovery code = %v", err)
		}

		// 5 tries per attempt.
		for i := 2; i < iam.AttemptMaxFailures; i++ { // the reused recovery code was failure 1
			if _, err := e.svc.LoginTOTP(e.ctx, res.AttemptToken, "999999", client); !errors.Is(err, iam.ErrInvalidCredentials) {
				t.Fatalf("try %d = %v", i, err)
			}
		}
		var rl *iam.RateLimitError
		var alert *iam.AlertError
		if _, err := e.svc.LoginTOTP(e.ctx, res.AttemptToken, "999998", client); !errors.As(err, &rl) || !errors.As(err, &alert) || !alert.SecondFactor || alert.UserID != u.ID {
			t.Errorf("5th failure = %v; want a lockout that alerts the owner", err)
		}
		if _, err := e.svc.LoginTOTP(e.ctx, res.AttemptToken, totpNow(t, secret, 0), client); !errors.Is(err, iam.ErrUnauthenticated) {
			t.Errorf("attempt after lockout = %v", err)
		}
		// 10 failures per hour per account, across attempts (and IPs): even a correct code is refused now.
		for range 5 {
			res, _ = e.svc.LoginPassword(e.ctx, u.Email, password, iam.Client{IP: netip.MustParseAddr("198.51.100.1")}, "")
			_, _ = e.svc.LoginTOTP(e.ctx, res.AttemptToken, "999997", client)
		}
		res, _ = e.svc.LoginPassword(e.ctx, u.Email, password, client, "")
		if _, err := e.svc.LoginTOTP(e.ctx, res.AttemptToken, totpNow(t, secret, 0), client); !errors.As(err, &rl) {
			t.Errorf("per-account second-factor lockout = %v", err)
		}
	})

	// IAM-1: parallel guesses are counted before they are checked, so a burst never gets more tries than the limits.
	t.Run("parallel guesses stay within the limits", func(t *testing.T) {
		u := e.member(t, e.org, authz.RoleAnalyst)
		secret, _, _ := e.svc.BeginTOTP(u)
		if err := e.svc.ConfirmTOTP(e.ctx, u.ID, secret, totpNow(t, secret, 0)); err != nil {
			t.Fatal(err)
		}
		burst := func(try func() error) (checked int) {
			var mu sync.Mutex
			var wg sync.WaitGroup
			for range 20 {
				wg.Go(func() {
					err := try()
					var alert *iam.AlertError // the try that used up the attempt
					if errors.Is(err, iam.ErrInvalidCredentials) || errors.As(err, &alert) {
						mu.Lock()
						checked++
						mu.Unlock()
					}
				})
			}
			wg.Wait()
			return checked
		}
		res, err := e.svc.LoginPassword(e.ctx, u.Email, password, client, "")
		if err != nil || res.AttemptToken == "" {
			t.Fatal(res, err)
		}
		if n := burst(func() error { _, err := e.svc.LoginTOTP(e.ctx, res.AttemptToken, "999999", client); return err }); n > iam.AttemptMaxFailures {
			t.Errorf("%d second-factor guesses checked for one attempt, want at most %d", n, iam.AttemptMaxFailures)
		}
		other := iam.Client{IP: netip.MustParseAddr("198.51.100.77")}
		if n := burst(func() error { _, err := e.svc.LoginPassword(e.ctx, u.Email, "wrong password", other, ""); return err }); n > 5 {
			t.Errorf("%d password guesses checked, want at most 5", n)
		}
	})

	t.Run("passkeys", func(t *testing.T) {
		u := e.member(t, e.org, authz.RoleViewer)
		key := newSoftKey(t, rpID, rpOrigin)
		cc, sd, err := e.svc.BeginPasskeyRegistration(e.ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		if cc.Response.AuthenticatorSelection.UserVerification != "required" {
			t.Errorf("selection = %+v", cc.Response.AuthenticatorSelection)
		}
		pk, err := e.svc.FinishPasskeyRegistration(e.ctx, u.ID, *sd, key.register(t, cc), "Laptop")
		if err != nil || !pk.BackupEligible || pk.Name != "Laptop" {
			t.Fatalf("register = %+v, %v", pk, err)
		}
		// A user with a passkey needs it (or TOTP/recovery) after the password.
		res, err := e.svc.LoginPassword(e.ctx, u.Email, password, client, "")
		if err != nil || res.Session != nil || res.Methods[0] != "passkey" {
			t.Fatalf("password step = %+v, %v", res, err)
		}

		handle := binary.BigEndian.AppendUint64(nil, uint64(u.ID))
		ca, lsd, err := e.svc.BeginPasskeyLogin()
		if err != nil {
			t.Fatal(err)
		}
		ns, err := e.svc.FinishPasskeyLogin(e.ctx, *lsd, key.login(t, ca, handle), "", client)
		if err != nil || ns.Session.AAL != 2 || ns.Session.AuthMethod != "passkey" {
			t.Fatalf("passkey login = %+v, %v", ns, err)
		}
		// As second factor after the password.
		ca, lsd, _ = e.svc.BeginPasskeyLogin()
		if ns, err = e.svc.FinishPasskeyLogin(e.ctx, *lsd, key.login(t, ca, handle), res.AttemptToken, client); err != nil || ns.Session.AAL != 2 {
			t.Fatalf("passkey second factor = %+v, %v", ns, err)
		}
		// A foreign key or a replayed challenge fails.
		ca, lsd, _ = e.svc.BeginPasskeyLogin()
		if _, err := e.svc.FinishPasskeyLogin(e.ctx, *lsd, newSoftKey(t, rpID, rpOrigin).login(t, ca, handle), "", client); !errors.Is(err, iam.ErrInvalidCredentials) {
			t.Errorf("unknown key = %v", err)
		}
		wrongOrigin := newSoftKey(t, rpID, "https://evil.test")
		wrongOrigin.id, wrongOrigin.priv = key.id, key.priv
		ca, lsd, _ = e.svc.BeginPasskeyLogin()
		if _, err := e.svc.FinishPasskeyLogin(e.ctx, *lsd, wrongOrigin.login(t, ca, handle), "", client); !errors.Is(err, iam.ErrInvalidCredentials) {
			t.Errorf("wrong origin = %v", err)
		}
	})

	t.Run("invitations", func(t *testing.T) {
		org, site := e.newOrg(t)
		owner := e.member(t, org, authz.RoleOwner)
		admin := e.member(t, org, authz.RoleAdmin)
		ownerP, _ := e.login(t, owner)
		adminP, _ := e.login(t, admin)

		if _, _, err := e.svc.Invite(e.ctx, adminP, iam.NewInvitation{OrgID: org, Email: email("x"), Role: authz.RoleOwner, Delivery: "email"}); !errors.Is(err, iam.ErrForbidden) {
			t.Errorf("admin invites owner = %v", err)
		}
		newbie := email("newbie")
		tok, inv, err := e.svc.Invite(e.ctx, ownerP, iam.NewInvitation{
			OrgID: org, Email: " " + strings.ToUpper(newbie), Role: authz.RoleMember, Delivery: "link",
			SiteGrants: []iam.InvitedSiteGrant{{SiteID: site, Role: authz.SiteRoleAnalyst}},
		})
		if err != nil || inv.Email != newbie {
			t.Fatalf("invite = %+v, %v", inv, err)
		}
		if _, _, err := e.svc.Invite(e.ctx, ownerP, iam.NewInvitation{OrgID: org, Email: newbie, Role: authz.RoleViewer, Delivery: "link"}); !errors.Is(err, iam.ErrConflict) {
			t.Errorf("second open invitation = %v", err)
		}
		// The invitee signs up through the copied link: no verification.
		u, err := e.svc.CreateUser(e.ctx, iam.NewUser{Email: newbie, Password: password})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.AcceptInvitation(e.ctx, tok, u.ID); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.AcceptInvitation(e.ctx, tok, u.ID); !errors.Is(err, iam.ErrInvitationInvalid) {
			t.Errorf("accepted twice = %v", err)
		}
		up, _ := e.login(t, u)
		if u, _ = e.db.UserByID(e.ctx, u.ID); u.EmailVerifiedAt != nil {
			t.Error("link invitation verified the email")
		}
		if !authz.Decide(up, authz.GoalsWrite, authz.Site(org, site, true)).Allowed() {
			t.Error("site grant from invitation missing")
		}

		// A second org cannot be joined with a copied link until the address is verified; an emailed one verifies it.
		org2, _ := e.newOrg(t)
		owner2 := e.member(t, org2, authz.RoleOwner)
		owner2P, _ := e.login(t, owner2)
		link2, _, _ := e.svc.Invite(e.ctx, owner2P, iam.NewInvitation{OrgID: org2, Email: newbie, Role: authz.RoleViewer, Delivery: "link"})
		if err := e.svc.AcceptInvitation(e.ctx, link2, u.ID); !errors.Is(err, iam.ErrEmailNotVerified) {
			t.Errorf("second org via link = %v", err)
		}
		_, inv2, _ := e.svc.Invite(e.ctx, owner2P, iam.NewInvitation{OrgID: org2, Email: email("other"), Role: authz.RoleViewer, Delivery: "email"})
		if err := e.svc.RevokeInvitation(e.ctx, org2, inv2.ID); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.RevokeInvitation(e.ctx, org, inv2.ID); !errors.Is(err, iam.ErrNotFound) {
			t.Errorf("revoke via other org = %v", err)
		}
		e.exec(t, `UPDATE invitations SET revoked_at = now() WHERE token_hash = sha256($1::bytea)`, []byte(link2))
		mail2, _, err := e.svc.Invite(e.ctx, owner2P, iam.NewInvitation{OrgID: org2, Email: newbie, Role: authz.RoleViewer, Delivery: "email"})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.AcceptInvitation(e.ctx, mail2, owner2.ID); !errors.Is(err, iam.ErrForbidden) {
			t.Errorf("accepted by another user = %v", err)
		}
		if err := e.svc.AcceptInvitation(e.ctx, mail2, u.ID); err != nil {
			t.Fatal(err)
		}
		if u, _ = e.db.UserByID(e.ctx, u.ID); u.EmailVerifiedAt == nil {
			t.Error("emailed invitation did not verify the email")
		}

		// An invitation accepted after the inviter was demoted is void.
		late := email("late")
		ltok, _, err := e.svc.Invite(e.ctx, adminP, iam.NewInvitation{OrgID: org, Email: late, Role: authz.RoleAdmin, Delivery: "email"})
		if err != nil {
			t.Fatal(err)
		}
		e.exec(t, `UPDATE memberships SET role = 'analyst' WHERE org_id = $1 AND user_id = $2`, org, admin.ID)
		lu, _ := e.svc.CreateUser(e.ctx, iam.NewUser{Email: late})
		if err := e.svc.AcceptInvitation(e.ctx, ltok, lu.ID); !errors.Is(err, iam.ErrInvitationInvalid) {
			t.Errorf("accepted after inviter demotion = %v", err)
		}
		// IAM-4: so is one whose inviter is disabled (until they are enabled again).
		boss := e.member(t, org, authz.RoleAdmin)
		bossP, _ := e.login(t, boss)
		offboarded := email("offboarded")
		dtok, _, err := e.svc.Invite(e.ctx, bossP, iam.NewInvitation{OrgID: org, Email: offboarded, Role: authz.RoleAdmin, Delivery: "email"})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.SetMemberDisabled(e.ctx, system, org, boss.ID, true); err != nil {
			t.Fatal(err)
		}
		du, _ := e.svc.CreateUser(e.ctx, iam.NewUser{Email: offboarded})
		if err := e.svc.AcceptInvitation(e.ctx, dtok, du.ID); !errors.Is(err, iam.ErrInvitationInvalid) {
			t.Errorf("accepted while the inviter is disabled = %v", err)
		}
		if _, err := e.svc.Invitation(e.ctx, "no-such-token"); !errors.Is(err, iam.ErrInvitationInvalid) {
			t.Errorf("unknown token = %v", err)
		}

		// The last owner cannot leave (deferred trigger).
		if _, err := e.db.Pool.Exec(e.ctx, `DELETE FROM memberships WHERE org_id = $1 AND user_id = $2`, org, owner.ID); err == nil ||
			!strings.Contains(err.Error(), "at least one owner") {
			t.Errorf("last owner removed: %v", err)
		}
	})

	t.Run("tokens", func(t *testing.T) {
		org, site := e.newOrg(t)
		owner := e.member(t, org, authz.RoleOwner)
		analyst := e.member(t, org, authz.RoleAnalyst)
		ownerP, _ := e.login(t, owner)
		analystP, _ := e.login(t, analyst)
		res := authz.Site(org, site, true)

		if _, _, err := e.svc.CreatePersonalToken(e.ctx, analystP, iam.TokenRequest{OrgID: org, Name: "x", Scopes: []authz.Permission{authz.MembersRead}}); !errors.Is(err, iam.ErrForbidden) {
			t.Errorf("scope above role = %v", err)
		}
		if _, _, err := e.svc.CreatePersonalToken(e.ctx, analystP, iam.TokenRequest{OrgID: org, Name: "x", Scopes: []authz.Permission{authz.StatsRead}, TTL: 400 * 24 * time.Hour}); !errors.Is(err, iam.ErrInvalidInput) {
			t.Errorf("TTL above policy = %v", err)
		}
		plain, tok, err := e.svc.CreatePersonalToken(e.ctx, analystP, iam.TokenRequest{OrgID: org, Name: "ci", Scopes: []authz.Permission{authz.ConfigWrite}})
		if err != nil || !strings.HasPrefix(plain, iam.PrefixPersonal) || tok.Last4 != plain[len(plain)-4:] ||
			tok.ExpiresAt == nil || time.Until(*tok.ExpiresAt) < 89*24*time.Hour {
			t.Fatalf("create PAT = %q %+v %v", plain, tok, err)
		}
		p, err := e.svc.VerifyToken(e.ctx, plain)
		if err != nil || p.Cred.Type != authz.CredPersonalToken || p.UserID != analyst.ID || p.AAL != 1 {
			t.Fatalf("verify = %+v, %v", p, err)
		}
		if !authz.Decide(p, authz.GoalsWrite, res).Allowed() || authz.Decide(p, authz.StatsRead, res).Outcome != authz.InsufficientScope {
			t.Error("PAT scope ∩ role")
		}
		if authz.Decide(p, authz.TokensManage, authz.Org(org), authz.Sensitive).Reason != authz.ReasonSessionRequired {
			t.Error("PAT may create tokens")
		}
		// Downgrade narrows the token on the next request.
		e.exec(t, `UPDATE memberships SET role = 'viewer' WHERE org_id = $1 AND user_id = $2`, org, analyst.ID)
		p, _ = e.svc.VerifyToken(e.ctx, plain)
		if d := authz.Decide(p, authz.GoalsWrite, res); d.Outcome != authz.Forbidden {
			t.Errorf("after downgrade = %+v", d)
		}
		// Org MFA blocks the PAT of a user without a second factor.
		e.exec(t, `UPDATE memberships SET role = 'analyst' WHERE org_id = $1 AND user_id = $2`, org, analyst.ID)
		e.exec(t, `UPDATE org_policies SET mfa_required = true WHERE org_id = $1`, org)
		p, _ = e.svc.VerifyToken(e.ctx, plain)
		if d := authz.Decide(p, authz.GoalsWrite, res); d.Reason != authz.ReasonMFARequired {
			t.Errorf("org MFA = %+v", d)
		}
		// IAM-5: ... so such a user cannot create one there (it would be refused on every call).
		if _, _, err := e.svc.CreatePersonalToken(e.ctx, analystP, iam.TokenRequest{OrgID: org, Name: "y", Scopes: []authz.Permission{authz.StatsRead}}); !errors.Is(err, iam.ErrInvalidInput) {
			t.Errorf("PAT without a second factor in an MFA org = %v", err)
		}
		e.exec(t, `UPDATE org_policies SET mfa_required = false WHERE org_id = $1`, org)
		// Expiry, revocation, removal.
		e.exec(t, `UPDATE api_tokens SET expires_at = now() - interval '1 second' WHERE id = $1`, tok.ID)
		if _, err := e.svc.VerifyToken(e.ctx, plain); !errors.Is(err, iam.ErrUnauthenticated) {
			t.Errorf("expired = %v", err)
		}
		e.exec(t, `UPDATE api_tokens SET expires_at = NULL WHERE id = $1`, tok.ID)
		if _, err := e.svc.VerifyToken(e.ctx, plain); err != nil {
			t.Fatal(err)
		}
		e.exec(t, `DELETE FROM memberships WHERE org_id = $1 AND user_id = $2`, org, analyst.ID)
		if _, err := e.svc.VerifyToken(e.ctx, plain); !errors.Is(err, iam.ErrUnauthenticated) {
			t.Errorf("removed member = %v", err)
		}
		plain2, tok2, err := e.svc.CreatePersonalToken(e.ctx, ownerP, iam.TokenRequest{OrgID: org, Name: "mine", Scopes: []authz.Permission{authz.StatsRead}, SiteIDs: []uint32{site}})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.RevokeToken(e.ctx, org+1000, tok2.ID); !errors.Is(err, iam.ErrNotFound) {
			t.Errorf("revoke via other org = %v", err)
		}
		if err := e.svc.RevokeToken(e.ctx, org, tok2.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.VerifyToken(e.ctx, plain2); !errors.Is(err, iam.ErrUnauthenticated) {
			t.Errorf("revoked = %v", err)
		}
		// Typos never reach the DB and fail like unknown tokens.
		if _, err := e.svc.VerifyToken(e.ctx, plain2[:20]+"x"+plain2[21:]); !errors.Is(err, iam.ErrUnauthenticated) {
			t.Errorf("typo = %v", err)
		}

		// Service accounts.
		if _, err := e.svc.CreateServiceAccount(e.ctx, analystP, iam.NewServiceAccount{OrgID: org, Name: "bot", Role: authz.RoleAdmin}); !errors.Is(err, iam.ErrForbidden) {
			t.Errorf("SA above creator = %v", err)
		}
		sa, err := e.svc.CreateServiceAccount(e.ctx, ownerP, iam.NewServiceAccount{OrgID: org, Name: "ingest", Role: authz.RoleAdmin, Kind: "ci"})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.svc.CreateServiceToken(e.ctx, ownerP, sa.ID, iam.TokenRequest{OrgID: org, Name: "n", Scopes: []authz.Permission{authz.IngestWrite}, NeverExpires: true}); !errors.Is(err, iam.ErrInvalidInput) {
			t.Errorf("non-expiring without policy = %v", err)
		}
		splain, _, err := e.svc.CreateServiceToken(e.ctx, ownerP, sa.ID, iam.TokenRequest{OrgID: org, Name: "n", Scopes: []authz.Permission{authz.IngestWrite}})
		if err != nil || !strings.HasPrefix(splain, iam.PrefixService) {
			t.Fatal(err)
		}
		sp, err := e.svc.VerifyToken(e.ctx, splain)
		if err != nil || sp.Kind != authz.KindServiceAccount || !authz.Decide(sp, authz.IngestWrite, res).Allowed() ||
			authz.Decide(sp, authz.StatsRead, res).Allowed() {
			t.Errorf("service token = %+v, %v", sp, err)
		}
		e.exec(t, `UPDATE service_accounts SET disabled_at = now() WHERE id = $1`, sa.ID)
		if _, err := e.svc.VerifyToken(e.ctx, splain); !errors.Is(err, iam.ErrUnauthenticated) {
			t.Errorf("disabled service account = %v", err)
		}
	})
}

// TestIntegrationAgentTokens covers agents' tokens (MCP concept §5, §12): the principal carries the agent from the token
// lookup, scopes are MCP areas only, owners and admins choose "never expires" whatever the org policy, a token from
// outside the allowed networks is ErrNetworkNotAllowed, and suspensions are watched per org.
func TestIntegrationAgentTokens(t *testing.T) {
	e := setup(t)
	org, _ := e.newOrg(t)
	owner := e.member(t, org, authz.RoleOwner)
	analyst := e.member(t, org, authz.RoleAnalyst)
	viewer := e.member(t, org, authz.RoleViewer)
	ownerP, _ := e.login(t, owner)
	analystP, _ := e.login(t, analyst)
	viewerP, _ := e.login(t, viewer)
	agent, err := e.svc.CreateServiceAccount(e.ctx, ownerP, iam.NewServiceAccount{OrgID: org, Name: "digest", Kind: "agent",
		Role: authz.RoleAnalyst, Group: "paperclip", SupervisorUserID: analyst.ID})
	if err != nil {
		t.Fatal(err)
	}
	read := []authz.Permission{authz.StatsRead}

	t.Run("principal and scopes", func(t *testing.T) {
		for _, sc := range []authz.Permission{authz.SharesManage, authz.IngestWrite, authz.TokensManage} {
			if _, _, err := e.svc.CreateServiceToken(e.ctx, ownerP, agent.ID, iam.TokenRequest{OrgID: org, Name: "x", Scopes: []authz.Permission{sc}}); !errors.Is(err, iam.ErrInvalidInput) {
				t.Errorf("agent scope %s = %v", sc, err)
			}
		}
		plain, _, err := e.svc.CreateServiceToken(e.ctx, ownerP, agent.ID, iam.TokenRequest{OrgID: org, Name: "x",
			Scopes: []authz.Permission{authz.GoalsWrite, authz.StatsRead}})
		if err != nil {
			t.Fatal(err)
		}
		p, err := e.svc.VerifyToken(e.ctx, plain)
		if err != nil || p.AgentAccount == nil || p.AgentAccount.Group != "paperclip" || p.AgentAccount.SupervisorUserID != analyst.ID {
			t.Errorf("agent principal = %+v, %v", p.AgentAccount, err)
		}
		e.exec(t, `UPDATE memberships SET role = 'viewer' WHERE org_id = $1 AND user_id = $2`, org, analyst.ID)
		// The refusal names who was refused (for the MCP audit), with nothing it could act with.
		if s, err := e.svc.VerifyToken(e.ctx, plain); !errors.Is(err, iam.ErrAgentUnsupervised) || s.OrgID != org ||
			s.ServiceAccountID != agent.ID || s.Cred.ID != p.Cred.ID || s.Grants.Orgs != nil || s.Policies != nil {
			t.Errorf("supervisor below the agent's role = %+v, %v", s, err)
		}
		e.exec(t, `UPDATE memberships SET role = 'analyst' WHERE org_id = $1 AND user_id = $2`, org, analyst.ID)
		e.exec(t, `UPDATE service_accounts SET allowed_cidrs = '{198.51.100.0/24}' WHERE id = $1`, agent.ID)
		if _, err := e.svc.VerifyToken(e.ctx, plain); !errors.Is(err, iam.ErrNetworkNotAllowed) {
			t.Errorf("outside the allowed networks = %v", err)
		}
		if p, err := e.svc.VerifyToken(iam.WithClientIP(e.ctx, netip.MustParseAddr("198.51.100.7")), plain); err != nil || p.AgentAccount == nil {
			t.Errorf("inside the allowed networks = %+v, %v", p, err)
		}
		e.exec(t, `UPDATE service_accounts SET allowed_cidrs = NULL WHERE id = $1`, agent.ID)
		ci, err := e.svc.CreateServiceAccount(e.ctx, ownerP, iam.NewServiceAccount{OrgID: org, Name: "ci", Kind: "ci", Role: authz.RoleViewer})
		if err != nil {
			t.Fatal(err)
		}
		cplain, _, err := e.svc.CreateServiceToken(e.ctx, ownerP, ci.ID, iam.TokenRequest{OrgID: org, Name: "ci", Scopes: read})
		if err != nil {
			t.Fatal(err)
		}
		if p, err := e.svc.VerifyToken(e.ctx, cplain); err != nil || p.AgentAccount != nil {
			t.Errorf("ci principal = %+v, %v", p.AgentAccount, err)
		}
	})

	t.Run("never expires", func(t *testing.T) {
		// Owners and admins choose it per agent without the org policy; nobody else, and other service tokens need it.
		if _, tok, err := e.svc.CreateServiceToken(e.ctx, ownerP, agent.ID, iam.TokenRequest{OrgID: org, Name: "n", Scopes: read, NeverExpires: true}); err != nil || tok.ExpiresAt != nil {
			t.Errorf("owner, never = %+v, %v", tok, err)
		}
		if _, _, err := e.svc.CreateServiceToken(e.ctx, analystP, agent.ID, iam.TokenRequest{OrgID: org, Name: "n", Scopes: read, NeverExpires: true}); !errors.Is(err, iam.ErrInvalidInput) {
			t.Errorf("analyst, never = %v", err)
		}
		if _, _, err := e.svc.CreateServiceToken(e.ctx, system, agent.ID, iam.TokenRequest{OrgID: org, Name: "n", Scopes: read, NeverExpires: true}); !errors.Is(err, iam.ErrInvalidInput) {
			t.Errorf("CLI, never = %v", err)
		}
		ci, err := e.svc.CreateServiceAccount(e.ctx, ownerP, iam.NewServiceAccount{OrgID: org, Name: "ci2", Kind: "ci", Role: authz.RoleViewer})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.svc.CreateServiceToken(e.ctx, ownerP, ci.ID, iam.TokenRequest{OrgID: org, Name: "n", Scopes: read, NeverExpires: true}); !errors.Is(err, iam.ErrInvalidInput) {
			t.Errorf("ci, never without the org policy = %v", err)
		}
	})

	t.Run("SetTokenRestrictions", func(t *testing.T) {
		_, pat, err := e.svc.CreatePersonalToken(e.ctx, analystP, iam.TokenRequest{OrgID: org, Name: "pat", Scopes: read})
		if err != nil {
			t.Fatal(err)
		}
		narrow := authz.Restrictions{WriteMode: authz.WriteRead}
		if _, err := e.svc.SetTokenRestrictions(e.ctx, ownerP, pat, narrow); !errors.Is(err, iam.ErrForbidden) {
			t.Errorf("someone else's PAT = %v", err)
		}
		if got, err := e.svc.SetTokenRestrictions(e.ctx, analystP, pat, narrow); err != nil || got.Restrictions.WriteMode != authz.WriteRead {
			t.Errorf("own PAT = %+v, %v", got.Restrictions, err)
		}
		if _, err := e.svc.SetTokenRestrictions(e.ctx, analystP, pat, authz.Restrictions{WriteMode: "maybe"}); !errors.Is(err, iam.ErrInvalidInput) {
			t.Errorf("invalid restrictions = %v", err)
		}
		_, at, err := e.svc.CreateServiceToken(e.ctx, ownerP, agent.ID, iam.TokenRequest{OrgID: org, Name: "a", Scopes: read})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.SetTokenRestrictions(e.ctx, viewerP, at, narrow); !errors.Is(err, iam.ErrForbidden) {
			t.Errorf("viewer on an analyst agent's token = %v", err)
		}
		if got, err := e.svc.SetTokenRestrictions(e.ctx, ownerP, at, authz.Restrictions{}); err != nil || got.Restrictions.WriteMode != authz.WritePropose {
			t.Errorf("agent token without a write mode = %+v, %v (want propose)", got.Restrictions, err)
		}
		admin, err := e.svc.CreateServiceAccount(e.ctx, ownerP, iam.NewServiceAccount{OrgID: org, Name: "adm", Role: authz.RoleAdmin})
		if err != nil {
			t.Fatal(err)
		}
		_, st, err := e.svc.CreateServiceToken(e.ctx, ownerP, admin.ID, iam.TokenRequest{OrgID: org, Name: "s", Scopes: read})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.SetTokenRestrictions(e.ctx, analystP, st, narrow); !errors.Is(err, iam.ErrForbidden) {
			t.Errorf("analyst on an admin account's token = %v", err)
		}
		if _, err := e.svc.SetTokenRestrictions(e.ctx, ownerP, iam.Token{OrgID: org, ID: st.ID, Kind: iam.TokenKindService}, narrow); !errors.Is(err, iam.ErrForbidden) {
			t.Errorf("legacy token without an owner = %v", err)
		}
	})

	t.Run("write mode of stored restrictions", func(t *testing.T) {
		// A token from before 00108 stores '{}': an agent's still proposes; an explicit direct stays; others stay direct.
		ci, err := e.svc.CreateServiceAccount(e.ctx, ownerP, iam.NewServiceAccount{OrgID: org, Name: "ci3", Kind: "ci", Role: authz.RoleViewer})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			sa     int64
			stored string
			want   string
		}{
			{agent.ID, `{}`, authz.WritePropose},
			{agent.ID, `{"write_mode": "direct"}`, authz.WriteDirect},
			{ci.ID, `{}`, ""},
		} {
			plain, tok, err := e.svc.CreateServiceToken(e.ctx, ownerP, c.sa, iam.TokenRequest{OrgID: org, Name: "w", Scopes: read})
			if err != nil {
				t.Fatal(err)
			}
			e.exec(t, `UPDATE api_tokens SET restrictions = $1 WHERE id = $2`, c.stored, tok.ID)
			p, err := e.svc.VerifyToken(e.ctx, plain)
			if err != nil || p.Cred.Restrictions.WriteMode != c.want {
				t.Errorf("sa %d, stored %s: write mode = %q, %v; want %q", c.sa, c.stored, p.Cred.Restrictions.WriteMode, err, c.want)
			}
			if p, err := e.svc.TokenPrincipal(e.ctx, org, tok.ID); err != nil || p.Cred.Restrictions.WriteMode != c.want {
				t.Errorf("TokenPrincipal sa %d, stored %s: write mode = %q, %v; want %q", c.sa, c.stored, p.Cred.Restrictions.WriteMode, err, c.want)
			}
		}
	})

	t.Run("WatchAgents per org", func(t *testing.T) {
		// The supervisor also supervises an agent in a second org: disabling their account suspends both, each in its org.
		org2, _ := e.newOrg(t)
		if err := e.svc.AddMember(e.ctx, system, org2, analyst.ID, authz.Membership{Role: authz.RoleAnalyst}); err != nil {
			t.Fatal(err)
		}
		agent2, err := e.svc.CreateServiceAccount(e.ctx, system, iam.NewServiceAccount{OrgID: org2, Name: "other", Kind: "agent",
			Role: authz.RoleViewer, SupervisorUserID: analyst.ID})
		if err != nil {
			t.Fatal(err)
		}
		changes := func(disabled bool) []iam.AgentChange {
			t.Helper()
			w, err := e.svc.WatchAgents(e.ctx, analyst.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.svc.SetMemberDisabled(e.ctx, system, org, analyst.ID, disabled); err != nil {
				t.Fatal(err)
			}
			c, err := w(e.ctx)
			if err != nil {
				t.Fatal(err)
			}
			return c
		}
		got := changes(true)
		if len(got) != 2 || got[0].OrgID != org || got[0].Agent.ID != agent.ID || !got[0].Suspended ||
			got[1].OrgID != org2 || got[1].Agent.ID != agent2.ID || !got[1].Suspended {
			t.Errorf("disabled = %+v", got)
		}
		if again, err := e.svc.WatchAgents(e.ctx, analyst.ID); err != nil {
			t.Fatal(err)
		} else if c, _ := again(e.ctx); len(c) != 0 { // already suspended: nothing changes, nothing is audited twice
			t.Errorf("no change = %+v", c)
		}
		got = changes(false)
		if len(got) != 2 || got[0].Suspended || got[1].Suspended || got[1].OrgID != org2 {
			t.Errorf("enabled = %+v", got)
		}
	})
}
