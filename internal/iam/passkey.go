package iam

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// Passkeys (§5.1): resident keys, user verification required, a passkey login is AAL 2. The ceremonies are
// library-level: the HTTP layer keeps the SessionData between Begin and Finish (e.g. in the login attempt or a
// short-lived signed cookie) and parses the browser's JSON with protocol.ParseCredential*ResponseBody.

// waUser adapts a User to webauthn.User. The user handle is the 8-byte big-endian user id (not personal data).
type waUser struct {
	u     User
	creds []webauthn.Credential
}

func (w waUser) WebAuthnID() []byte                         { return userHandle(w.u.ID) }
func (w waUser) WebAuthnName() string                       { return w.u.Email }
func (w waUser) WebAuthnCredentials() []webauthn.Credential { return w.creds }
func (w waUser) WebAuthnDisplayName() string {
	if w.u.Name != "" {
		return w.u.Name
	}
	return w.u.Email
}

func userHandle(id int64) []byte { return binary.BigEndian.AppendUint64(nil, uint64(id)) } //nolint:gosec // G115: user ids are positive; same bits back in loadWAUser

func (s *Service) loadWAUser(ctx context.Context, userID int64) (waUser, error) {
	u, err := s.store.UserByID(ctx, userID)
	if err != nil {
		return waUser{}, err
	}
	pks, err := s.store.ListPasskeys(ctx, userID)
	if err != nil {
		return waUser{}, err
	}
	w := waUser{u: u}
	for _, p := range pks {
		c := webauthn.Credential{
			ID: p.CredentialID, PublicKey: p.PublicKey,
			Flags:         webauthn.CredentialFlags{UserPresent: true, UserVerified: p.UVInitialized, BackupEligible: p.BackupEligible, BackupState: p.BackupState},
			Authenticator: webauthn.Authenticator{AAGUID: p.AAGUID, SignCount: p.SignCount},
		}
		for _, t := range p.Transports {
			c.Transport = append(c.Transport, protocol.AuthenticatorTransport(t))
		}
		w.creds = append(w.creds, c)
	}
	return w, nil
}

// BeginPasskeyRegistration starts adding a passkey to the user's account (session only, step-up: §3.4).
func (s *Service) BeginPasskeyRegistration(ctx context.Context, userID int64) (*protocol.CredentialCreation, *webauthn.SessionData, error) {
	if s.wa == nil {
		return nil, nil, ErrDisabled
	}
	w, err := s.loadWAUser(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	excl := make([]protocol.CredentialDescriptor, len(w.creds))
	for i, c := range w.creds {
		excl[i] = c.Descriptor()
	}
	return s.wa.BeginRegistration(w, webauthn.WithExclusions(excl))
}

// FinishPasskeyRegistration verifies the authenticator's response and stores the passkey.
func (s *Service) FinishPasskeyRegistration(ctx context.Context, userID int64, sd webauthn.SessionData,
	resp *protocol.ParsedCredentialCreationData, name string) (Passkey, error) {
	if s.wa == nil {
		return Passkey{}, ErrDisabled
	}
	w, err := s.loadWAUser(ctx, userID)
	if err != nil {
		return Passkey{}, err
	}
	c, err := s.wa.CreateCredential(w, sd, resp)
	if err != nil {
		return Passkey{}, fmt.Errorf("%w: %w", ErrInvalidCredentials, err)
	}
	p := Passkey{
		UserID: userID, CredentialID: c.ID, PublicKey: c.PublicKey, SignCount: c.Authenticator.SignCount,
		AAGUID: c.Authenticator.AAGUID, BackupEligible: c.Flags.BackupEligible, BackupState: c.Flags.BackupState,
		UVInitialized: c.Flags.UserVerified, Name: name,
	}
	for _, t := range c.Transport {
		p.Transports = append(p.Transports, string(t))
	}
	return s.store.AddPasskey(ctx, p)
}

// BeginPasskeyLogin starts a discoverable (username-less) login.
func (s *Service) BeginPasskeyLogin() (*protocol.CredentialAssertion, *webauthn.SessionData, error) {
	if s.wa == nil {
		return nil, nil, ErrDisabled
	}
	return s.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
}

// FinishPasskeyLogin verifies the assertion and creates an AAL 2 session. With attemptToken it completes a
// password login attempt instead (the passkey must belong to the same user).
func (s *Service) FinishPasskeyLogin(ctx context.Context, sd webauthn.SessionData, resp *protocol.ParsedCredentialAssertionData,
	attemptToken string, c Client) (NewSession, error) {
	u, err := s.verifyPasskey(ctx, sd, resp)
	if err != nil {
		return NewSession{}, err
	}
	if attemptToken != "" {
		a, err := s.store.LoginAttemptByHash(ctx, sha(attemptToken))
		if err != nil || a.UserID != u.ID {
			return NewSession{}, ErrUnauthenticated
		}
		if err := s.store.DeleteLoginAttempt(ctx, sha(attemptToken)); errors.Is(err, ErrNotFound) {
			return NewSession{}, ErrUnauthenticated // completed by a parallel request
		} else if err != nil {
			return NewSession{}, err
		}
	}
	method := "passkey"
	if attemptToken != "" {
		method = "password"
	}
	return s.startSession(ctx, u.ID, method, 2, s.now(), c)
}

// verifyPasskey validates a discoverable assertion and records the credential's use; it returns the user.
func (s *Service) verifyPasskey(ctx context.Context, sd webauthn.SessionData, resp *protocol.ParsedCredentialAssertionData) (User, error) {
	if s.wa == nil {
		return User{}, ErrDisabled
	}
	var found waUser
	handler := func(_, handle []byte) (webauthn.User, error) {
		if len(handle) != 8 {
			return nil, ErrNotFound
		}
		w, err := s.loadWAUser(ctx, int64(binary.BigEndian.Uint64(handle))) //nolint:gosec // G115: inverse of userHandle(int64), same bits
		found = w
		return w, err
	}
	_, cred, err := s.wa.ValidatePasskeyLogin(handler, sd, resp)
	if err != nil {
		var pe *protocol.Error
		if errors.As(err, &pe) || errors.Is(err, ErrNotFound) {
			return User{}, ErrInvalidCredentials
		}
		return User{}, err
	}
	if found.u.Status != "active" || cred.Authenticator.CloneWarning {
		return User{}, ErrInvalidCredentials
	}
	if err := s.store.UpdatePasskeyUse(ctx, cred.ID, cred.Authenticator.SignCount, cred.Flags.BackupState, cred.Flags.UserVerified); err != nil {
		return User{}, err
	}
	return found.u, nil
}
