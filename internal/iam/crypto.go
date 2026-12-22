package iam

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6238 TOTP is defined over HMAC-SHA1; authenticator apps expect it
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Password policy and argon2id parameters (§5.2).
const (
	PasswordMinLen = 15
	PasswordMaxLen = 256

	argonMemory  = 64 * 1024 // KiB
	argonTime    = 2
	argonThreads = 1
	argonSaltLen = 16
	argonKeyLen  = 32
)

// hashSlots bounds concurrent argon2id hashes (64 MiB each), so a login burst cannot exhaust memory.
var hashSlots = make(chan struct{}, runtime.GOMAXPROCS(0))

// ValidatePassword applies the §5.2 policy: 15 to 256 characters, no composition rules.
// ponytail: no bundled common-password list yet; at 15+ characters it rejects almost nothing. Add it with HIBP.
func ValidatePassword(pw string) error {
	n := utf8.RuneCountInString(pw)
	if n < PasswordMinLen || n > PasswordMaxLen {
		return fmt.Errorf("%w: password must have %d to %d characters", ErrInvalidInput, PasswordMinLen, PasswordMaxLen)
	}
	return nil
}

// HashPassword returns an argon2id PHC string.
func HashPassword(pw string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argonKey(pw, salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

func argonKey(pw string, salt []byte, t, m uint32, p uint8, n uint32) []byte {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	return argon2.IDKey([]byte(pw), salt, t, m, p, n)
}

// CheckPassword compares pw with a PHC hash in constant time. rehash reports that the stored parameters are
// below the current ones (rehash on successful login).
func CheckPassword(phc, pw string) (ok, rehash bool, err error) {
	parts := strings.Split(phc, "$") // "", "argon2id", "v=19", "m=..,t=..,p=..", salt, key
	if len(parts) != 6 || parts[1] != "argon2id" || parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return false, false, errors.New("iam: unsupported password hash")
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || m == 0 || t == 0 || p == 0 {
		return false, false, errors.New("iam: malformed password hash")
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	key, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(key) == 0 {
		return false, false, errors.New("iam: malformed password hash")
	}
	got := argonKey(pw, salt, t, m, p, uint32(len(key))) //nolint:gosec // G115: key is a decoded hash of a few dozen bytes
	ok = subtle.ConstantTimeCompare(got, key) == 1
	return ok, ok && (m < argonMemory || t < argonTime || len(key) < argonKeyLen), nil
}

// dummyHash is verified for unknown emails so the response time does not reveal accounts (§5.2).
var dummyHash = func() string {
	h, err := HashPassword("adnek-dummy-password-never-matches")
	if err != nil {
		panic(err)
	}
	return h
}()

// TOTP parameters (§5.1): RFC 6238, SHA-1, 6 digits, 30 s, ±1 step.
const (
	totpPeriod = 30
	totpDigits = 6
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTOTPSecret returns a random 160-bit secret, base32 encoded as authenticator apps expect.
func NewTOTPSecret() string {
	b := make([]byte, 20)
	_, _ = rand.Read(b) // crypto/rand.Read never fails (Go 1.24+)
	return b32.EncodeToString(b)
}

// TOTPURI returns the otpauth:// URI for the QR code.
func TOTPURI(issuer, account, secret string) string {
	v := url.Values{"secret": {secret}, "issuer": {issuer}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	return "otpauth://totp/" + url.PathEscape(issuer+":"+account) + "?" + v.Encode()
}

// TOTPCode computes the code of a time step (RFC 4226 dynamic truncation).
func TOTPCode(secret []byte, step int64) string {
	mac := hmac.New(sha1.New, secret)
	_ = binary.Write(mac, binary.BigEndian, uint64(step)) //nolint:gosec // G115: RFC 4226 counter; steps are positive (Unix time / 30)
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", totpDigits, v%1_000_000)
}

// VerifyTOTP checks code against the steps around now (±1) and returns the matching step, which the caller
// must consume (replay protection: a step is accepted only if greater than the last used one).
func VerifyTOTP(secretB32, code string, now time.Time) (step int64, ok bool) {
	secret, err := b32.DecodeString(strings.ToUpper(secretB32))
	code = strings.ReplaceAll(code, " ", "")
	if err != nil || len(code) != totpDigits {
		return 0, false
	}
	cur := now.Unix() / totpPeriod
	for _, s := range []int64{cur - 1, cur, cur + 1} {
		if subtle.ConstantTimeCompare([]byte(TOTPCode(secret, s)), []byte(code)) == 1 {
			return s, true
		}
	}
	return 0, false
}

// Recovery codes (§5.1): 10 codes of 10 base32 characters (50 bits), stored as SHA-256.
const recoveryCodes = 10

// NewRecoveryCodes returns plaintext codes (shown once) and their hashes.
func NewRecoveryCodes() (codes []string, hashes [][]byte) {
	for range recoveryCodes {
		b := make([]byte, 7)
		_, _ = rand.Read(b)
		c := b32.EncodeToString(b)[:10]
		codes = append(codes, c[:5]+"-"+c[5:])
		hashes = append(hashes, hashRecoveryCode(c))
	}
	return codes, hashes
}

func hashRecoveryCode(code string) []byte {
	c := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code))
	sum := sha256.Sum256([]byte(c))
	return sum[:]
}

// randomToken returns 32 random bytes, base64url encoded (session cookies, login attempts, invitations).
func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func sha(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

// Sealer encrypts secrets at rest (TOTP secrets, SSO client secrets and SP keys, channel URLs and secrets, sealed
// browser state; §8.3): AES-256-GCM with a random data key per value, the data key wrapped with the key-encryption
// key (KEK). The KEK is derived from ADNEK_SECRET_KEY with HKDF-SHA256 for this one purpose, and every value names
// the key that sealed it, so the key can be rotated (ADNEK_SECRET_KEY_PREVIOUS, `adnek secrets rotate`).
//
//	v3: 3 | key id(4) | nonce(12) | wrapped DEK(48) | nonce(12) | ciphertext   (AAD: the header and the binding)
//	v2: 2 | key id(4) | nonce(12) | wrapped DEK(48) | nonce(12) | ciphertext   (key id = HKDF(root, "adnek key id"); opened, never written)
//	v1: 1 | nonce(12) | wrapped DEK(48) | nonce(12) | ciphertext               (raw root key; opened, never written)
type Sealer struct {
	kid    [4]byte
	keks   map[[4]byte]cipher.AEAD // v2, by key id: current and previous
	legacy []cipher.AEAD           // v1: the raw current and previous keys
}

const (
	sealV1 = 1
	sealV2 = 2
	sealV3 = 3
)

// NewSealer takes the 32-byte root key (ADNEK_SECRET_KEY) and optionally previous root keys whose sealed values
// it still opens.
func NewSealer(key []byte, previous ...[]byte) (*Sealer, error) {
	s := &Sealer{keks: map[[4]byte]cipher.AEAD{}}
	for i, root := range append([][]byte{key}, previous...) {
		if root == nil && i > 0 {
			continue
		}
		raw, err := gcm(root)
		if err != nil {
			return nil, fmt.Errorf("iam: secret key: %w", err)
		}
		kek, err := hkdf.Key(sha256.New, root, nil, "adnek seal v2", 32)
		if err != nil {
			return nil, err
		}
		a, err := gcm(kek)
		if err != nil {
			return nil, err
		}
		id := KeyID(root)
		if i == 0 {
			s.kid = id
		}
		s.keks[id], s.legacy = a, append(s.legacy, raw)
	}
	return s, nil
}

// KeyID is the public id of a root key (4 bytes), stored in front of every value it seals.
func KeyID(root []byte) [4]byte {
	b, _ := hkdf.Key(sha256.New, root, nil, "adnek key id", 4)
	return [4]byte(b)
}

// Current reports whether sealed was sealed with the current key and a binding (false: a rotation still has to re-seal
// it).
func (s *Sealer) Current(sealed []byte) bool {
	return len(sealed) > 5 && sealed[0] == sealV3 && [4]byte(sealed[1:5]) == s.kid
}

func gcm(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("key must be 32 bytes")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// Seal encrypts plaintext for binding: what the value is and whose (SealedIn, or a fixed purpose such as a state
// cookie's). Open needs the same binding, so a value moved to another row, column or purpose does not open.
func (s *Sealer) Seal(plaintext []byte, binding string) ([]byte, error) {
	dek := make([]byte, 32)
	n1 := make([]byte, 12)
	n2 := make([]byte, 12)
	for _, b := range [][]byte{dek, n1, n2} {
		_, _ = rand.Read(b)
	}
	d, err := gcm(dek)
	if err != nil {
		return nil, err
	}
	hdr := append([]byte{sealV3}, s.kid[:]...)
	aad := append(slices.Clone(hdr), binding...)
	out := append(append([]byte{}, hdr...), n1...)
	out = s.keks[s.kid].Seal(out, n1, dek, aad)
	out = append(out, n2...)
	return d.Seal(out, n2, plaintext, aad), nil
}

// Open decrypts a value produced by Seal for binding with the current or a previous key. v1 and v2 values (sealed
// before bindings existed) open whatever the binding; `adnek secrets rotate` re-seals them as v3.
func (s *Sealer) Open(sealed []byte, binding string) ([]byte, error) {
	var (
		hdr, aad []byte
		keks     []cipher.AEAD
	)
	switch {
	case len(sealed) >= 1+12+48+12+16 && sealed[0] == sealV1:
		hdr, keks = sealed[:1], s.legacy
		aad = hdr
	case len(sealed) >= 5+12+48+12+16 && (sealed[0] == sealV2 || sealed[0] == sealV3):
		k, ok := s.keks[[4]byte(sealed[1:5])]
		if !ok {
			return nil, errors.New("iam: sealed with an unknown key (set ADNEK_SECRET_KEY_PREVIOUS to the key it was sealed with)")
		}
		hdr, keks = sealed[:5], []cipher.AEAD{k}
		aad = hdr
		if sealed[0] == sealV3 {
			aad = append(slices.Clone(hdr), binding...)
		}
	default:
		return nil, errors.New("iam: malformed sealed secret")
	}
	body := sealed[len(hdr):]
	for _, kek := range keks {
		dek, err := kek.Open(nil, body[:12], body[12:60], aad)
		if err != nil {
			continue
		}
		d, err := gcm(dek)
		if err != nil {
			return nil, err
		}
		return d.Open(nil, body[60:72], body[72:], aad)
	}
	return nil, errors.New("iam: unwrap secret: no key opens it")
}

// Bindings of the values iam seals.
const (
	totpColumn    = "users.totp_secret_enc"
	webauthnState = "webauthn_state" // the passkey ceremony state the browser carries
)

// SealedIn is the binding of a sealed column value: "table.column:owner", the owner being the row's user or org id.
func SealedIn(column string, owner int64) string { return column + ":" + itoa(owner) }

// itoa avoids importing strconv at every call site.
func itoa(n int64) string { return strconv.FormatInt(n, 10) }
