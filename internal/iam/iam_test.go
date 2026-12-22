package iam

import (
	"bytes"
	"encoding/base64"
	"errors"
	"net/netip"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
)

func TestTOTPRFC6238(t *testing.T) {
	secret := []byte("12345678901234567890") // RFC 6238 appendix B, SHA-1
	for _, tt := range []struct {
		unix int64
		want string // last 6 of the 8-digit vectors
	}{{59, "287082"}, {1111111109, "081804"}, {1234567890, "005924"}, {20000000000, "353130"}} {
		if got := TOTPCode(secret, tt.unix/30); got != tt.want {
			t.Errorf("T=%d: %s, want %s", tt.unix, got, tt.want)
		}
	}
	b32secret := b32.EncodeToString(secret)
	now := time.Unix(1234567890, 0)
	for _, d := range []int64{-1, 0, 1} {
		code := TOTPCode(secret, now.Unix()/30+d)
		if step, ok := VerifyTOTP(b32secret, code, now); !ok || step != now.Unix()/30+d {
			t.Errorf("step %+d rejected", d)
		}
	}
	for _, d := range []int64{-2, 2} {
		if _, ok := VerifyTOTP(b32secret, TOTPCode(secret, now.Unix()/30+d), now); ok {
			t.Errorf("step %+d accepted", d)
		}
	}
	for _, bad := range []string{"", "12345", "abcdef", "1234567"} {
		if _, ok := VerifyTOTP(b32secret, bad, now); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	if s := NewTOTPSecret(); len(s) != 32 || !strings.HasPrefix(TOTPURI("adnek", "a@b.c", s), "otpauth://totp/adnek:a@b.c?") {
		t.Errorf("secret %q uri %q", s, TOTPURI("adnek", "a@b.c", s))
	}
}

func TestPasswords(t *testing.T) {
	h, err := HashPassword("correct horse battery staple")
	if err != nil || !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=2,p=1$") {
		t.Fatalf("hash %q, %v", h, err)
	}
	if ok, rehash, err := CheckPassword(h, "correct horse battery staple"); !ok || rehash || err != nil {
		t.Errorf("check = %v %v %v", ok, rehash, err)
	}
	if ok, _, _ := CheckPassword(h, "correct horse battery stapl"); ok {
		t.Error("wrong password accepted")
	}
	// Weaker stored parameters ask for a rehash.
	weak := strings.Replace(h, "m=65536", "m=19456", 1)
	weak = weak[:strings.LastIndex(weak, "$")+1] + b64(argonKey("pw-of-old-params", saltOf(t, h), 2, 19456, 1, 32))
	if ok, rehash, err := CheckPassword(weak, "pw-of-old-params"); !ok || !rehash || err != nil {
		t.Errorf("weak = %v %v %v", ok, rehash, err)
	}
	for _, bad := range []string{"", "$2a$10$abc", "$argon2id$v=19$m=x$a$b", "$argon2i$v=19$m=1,t=1,p=1$YQ$YQ"} {
		if _, _, err := CheckPassword(bad, "x"); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	for pw, ok := range map[string]bool{
		strings.Repeat("a", 14): false, strings.Repeat("a", 15): true, strings.Repeat("ä", 15): true,
		strings.Repeat("a", 256): true, strings.Repeat("a", 257): false,
	} {
		if err := ValidatePassword(pw); (err == nil) != ok || (err != nil && !errors.Is(err, ErrInvalidInput)) {
			t.Errorf("ValidatePassword(len %d) = %v", len(pw), err)
		}
	}
}

func saltOf(t *testing.T, phc string) []byte {
	t.Helper()
	parts := strings.Split(phc, "$")
	s, err := b64dec(parts[4])
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTokenFormat(t *testing.T) {
	re := regexp.MustCompile(`^adk[psor]_[0-9A-Za-z]{49}$`) // §6.2 secret-scanning pattern
	seen := map[string]bool{}
	for range 200 {
		for _, prefix := range []string{PrefixPersonal, PrefixService, PrefixOAuthAccess, PrefixOAuthRefresh} {
			tok := NewToken(prefix)
			if !re.MatchString(tok) || seen[tok] {
				t.Fatalf("bad or repeated token %q", tok)
			}
			seen[tok] = true
			if p, ok := ParseToken(tok); !ok || p != prefix {
				t.Fatalf("ParseToken(%q) = %q, %v", tok, p, ok)
			}
			// Any single-character typo fails the checksum (or the alphabet).
			b := []byte(tok)
			i := 5 + len(seen)%49
			b[i] = base62[(strings.IndexByte(base62, b[i])+1)%62]
			if _, ok := ParseToken(string(b)); ok {
				t.Fatalf("typo accepted: %q", b)
			}
		}
	}
	legacy := PrefixLegacy + strings.Repeat("A_-z", 10) + "abc"
	if p, ok := ParseToken(legacy); !ok || p != PrefixLegacy {
		t.Errorf("legacy = %q, %v", p, ok)
	}
	for _, bad := range []string{"", "adkp_", "adko_" + strings.Repeat("a", 49), "adk_" + strings.Repeat("a", 42) + "!", "Bearer x"} {
		if _, ok := ParseToken(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	if HashToken("x") != "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881" {
		t.Error("HashToken is not hex SHA-256")
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter("t", 5, 15*time.Minute)
	t0 := time.Unix(1_000_000, 0)
	for i := range 5 {
		if _, b := l.Blocked("k", t0); b {
			t.Fatalf("blocked after %d", i)
		}
		l.Add("k", t0.Add(time.Duration(i)*time.Minute))
	}
	ra, b := l.Blocked("k", t0.Add(5*time.Minute))
	if !b || ra != 10*time.Minute {
		t.Errorf("Blocked = %v, %v; want 10m", ra, b)
	}
	if _, b := l.Blocked("other", t0); b {
		t.Error("keys are not independent")
	}
	if _, b := l.Blocked("k", t0.Add(15*time.Minute)); b {
		t.Error("oldest event did not expire")
	}
	l.Reset("k")
	if _, b := l.Blocked("k", t0.Add(5*time.Minute)); b {
		t.Error("Reset")
	}
	if got := IPKey(netip.MustParseAddr("2001:db8:1:2:3:4:5:6")); got != "2001:db8:1:2::/64" {
		t.Errorf("IPKey v6 = %s", got)
	}
	if got := IPKey(netip.MustParseAddr("::ffff:203.0.113.9")); got != "203.0.113.9" {
		t.Errorf("IPKey v4-mapped = %s", got)
	}
	if ipPrefix(netip.MustParseAddr("203.0.113.9")) != "203.0.113.0/24" || ipPrefix(netip.MustParseAddr("2001:db8:1:2::1")) != "2001:db8:1::/48" || ipPrefix(netip.Addr{}) != "" {
		t.Error("ipPrefix")
	}
}

func TestSealer(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	s, err := NewSealer(key)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := s.Seal([]byte("JBSWY3DPEHPK3PXP"), "users.totp_secret_enc:1")
	if err != nil {
		t.Fatal(err)
	}
	ct2, _ := s.Seal([]byte("JBSWY3DPEHPK3PXP"), "users.totp_secret_enc:1")
	if bytes.Equal(ct, ct2) || bytes.Contains(ct, []byte("JBSWY3DP")) {
		t.Error("ciphertext is deterministic or contains the plaintext")
	}
	if pt, err := s.Open(ct, "users.totp_secret_enc:1"); err != nil || string(pt) != "JBSWY3DPEHPK3PXP" {
		t.Errorf("Open = %q, %v", pt, err)
	}
	// INJ-6: a value moved to another row or purpose does not open.
	for _, b := range []string{"users.totp_secret_enc:2", "sso_state", ""} {
		if _, err := s.Open(ct, b); err == nil {
			t.Errorf("opened with binding %q", b)
		}
	}
	ct[len(ct)-1] ^= 1
	if _, err := s.Open(ct, "users.totp_secret_enc:1"); err == nil {
		t.Error("tampered ciphertext opened")
	}
	other, _ := NewSealer(bytes.Repeat([]byte{8}, 32))
	if _, err := other.Open(ct2, "users.totp_secret_enc:1"); err == nil {
		t.Error("opened with the wrong key")
	}
	if _, err := NewSealer([]byte("short")); err == nil {
		t.Error("short key accepted")
	}
}

func TestRecoveryCodesAndEmail(t *testing.T) {
	codes, hashes := NewRecoveryCodes()
	if len(codes) != 10 || len(hashes) != 10 {
		t.Fatalf("%d codes", len(codes))
	}
	if !regexp.MustCompile(`^[A-Z2-7]{5}-[A-Z2-7]{5}$`).MatchString(codes[0]) {
		t.Errorf("code format %q", codes[0])
	}
	if !bytes.Equal(hashRecoveryCode(strings.ToLower(strings.ReplaceAll(codes[0], "-", " "))), hashes[0]) {
		t.Error("recovery code input not normalised")
	}
	for in, want := range map[string]string{" Alice@Example.COM ": "alice@example.com", "a@b": "a@b"} {
		if got, err := NormalizeEmail(in); err != nil || got != want {
			t.Errorf("NormalizeEmail(%q) = %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "alice", "Alice <a@b.c>", "a@b.c, c@d.e", strings.Repeat("a", 250) + "@b.cd"} {
		if _, err := NormalizeEmail(bad); err == nil {
			t.Errorf("NormalizeEmail(%q) accepted", bad)
		}
	}
}

func b64(b []byte) string             { return base64.RawStdEncoding.EncodeToString(b) }
func b64dec(s string) ([]byte, error) { return base64.RawStdEncoding.DecodeString(s) }

// sealV1 builds a value in the pre-rotation format (raw root key, no key id), as older versions stored it.
func sealV1For(t *testing.T, root, plaintext []byte) []byte {
	t.Helper()
	kek, _ := gcm(root)
	dek, n1, n2 := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 12), bytes.Repeat([]byte{3}, 12)
	d, _ := gcm(dek)
	out := append([]byte{1}, n1...)
	out = kek.Seal(out, n1, dek, []byte{1})
	out = append(out, n2...)
	return d.Seal(out, n2, plaintext, []byte{1})
}

// SEC-11: values carry the key id; v1 values still open; after a rotation the previous key opens old values and
// Current tells which ones still need re-sealing.
func TestSealerRotation(t *testing.T) {
	oldKey, newKey := bytes.Repeat([]byte{7}, 32), bytes.Repeat([]byte{9}, 32)
	old, _ := NewSealer(oldKey)
	v1 := sealV1For(t, oldKey, []byte("legacy"))
	if pt, err := old.Open(v1, "any binding"); err != nil || string(pt) != "legacy" { // sealed before bindings
		t.Fatalf("v1 = %q, %v", pt, err)
	}
	v2, _ := old.Seal([]byte("sealed-before"), "b")
	if id := KeyID(oldKey); v2[0] != 3 || !bytes.Equal(v2[1:5], id[:]) || !old.Current(v2) || old.Current(v1) {
		t.Fatalf("v2 header % x", v2[:5])
	}
	if bytes.Contains(v2, oldKey[:8]) {
		t.Error("raw key in output")
	}
	rotated, err := NewSealer(newKey, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][]byte{v1, v2} {
		if pt, err := rotated.Open(c, "b"); err != nil || rotated.Current(c) {
			t.Errorf("rotated.Open = %q, %v (current %v)", pt, err, rotated.Current(c))
		}
	}
	fresh, _ := rotated.Seal([]byte("after"), "b")
	if !rotated.Current(fresh) {
		t.Error("new value not under the current key")
	}
	if _, err := old.Open(fresh, "b"); err == nil {
		t.Error("old key opened a value of the new key")
	}
	newOnly, _ := NewSealer(newKey)
	if _, err := newOnly.Open(v2, "b"); err == nil {
		t.Error("opened without the previous key")
	}
}

func TestInPrefixes(t *testing.T) {
	nets := []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8::/32")}
	for ip, want := range map[string]bool{"203.0.113.9": true, "::ffff:203.0.113.9": true, "2001:db8::1": true, "198.51.100.1": false} {
		if got := inPrefixes(nets, netip.MustParseAddr(ip)); got != want {
			t.Errorf("%s: %v, want %v", ip, got, want)
		}
	}
	if inPrefixes(nets, netip.Addr{}) {
		t.Error("an unknown address (stdio) passed")
	}
}

func TestSupervisorGap(t *testing.T) {
	for _, tc := range []struct {
		name   string
		m      authz.Membership
		active bool
		role   authz.OrgRole
		vd     bool
		ok     bool
	}{
		{"analyst supervises analyst", authz.Membership{Role: authz.RoleAnalyst}, true, authz.RoleAnalyst, false, true},
		{"admin supervises viewer", authz.Membership{Role: authz.RoleAdmin}, true, authz.RoleViewer, false, true},
		{"viewer lacks analyst rights", authz.Membership{Role: authz.RoleViewer}, true, authz.RoleAnalyst, false, false},
		{"disabled supervisor", authz.Membership{Role: authz.RoleOwner}, false, authz.RoleViewer, false, false},
		{"visitor data needs visitor data", authz.Membership{Role: authz.RoleAnalyst}, true, authz.RoleAnalyst, true, false},
		{"visitor data held", authz.Membership{Role: authz.RoleAnalyst, VisitorData: true}, true, authz.RoleAnalyst, true, true},
	} {
		if err := supervisorGap(tc.m, tc.active, tc.role, tc.vd); (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrInvalidInput)) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	if !errors.Is(ErrAgentUnsupervised, ErrUnauthenticated) {
		t.Error("ErrAgentUnsupervised must be refused wherever ErrUnauthenticated is")
	}
}

// IAM-2: removing the last second factor downgrades the user's sessions; an IdP-asserted AAL 2 is not the user's own.
func TestSessionAAL(t *testing.T) {
	totp, none := User{TOTPSecretEnc: []byte{1}}, User{}
	for _, tt := range []struct {
		name string
		s    Session
		u    User
		want uint8
	}{
		{"factor kept", Session{AAL: 2}, totp, 2},
		{"passkey kept", Session{AAL: 2}, User{HasPasskey: true}, 2},
		{"last factor removed", Session{AAL: 2}, none, 1},
		{"idp mfa", Session{AAL: 2, AALFromIdP: true}, none, 2},
		{"one factor", Session{AAL: 1}, totp, 1},
	} {
		if got := sessionAAL(tt.s, tt.u); got != tt.want {
			t.Errorf("%s: AAL %d, want %d", tt.name, got, tt.want)
		}
	}
}
