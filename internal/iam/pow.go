package iam

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"math/bits"
	"strconv"
	"strings"
	"time"
)

// Proof of work against distributed password guessing (§5.6). The per-address limits cannot stop a botnet guessing
// one account, and a hard per-account cap would let anyone lock the owner out. So after PoWFreeFailures failed
// passwords for an account in PoWWindow, from any address, password sign-in and reset requests for it need a solved
// hashcash challenge: costly per guess, but never a lockout. Passkeys, SSO and API tokens are not affected.
const (
	PoWFreeFailures = 10
	PoWWindow       = 15 * time.Minute
	PoWChallengeTTL = 5 * time.Minute
	// Leading zero bits: 15 (about 32k SHA-256 on average, a second or so on a phone with crypto.subtle) and one more
	// per further PoWFreeFailures failures, at most 17 (a few seconds on a phone).
	powMinBits, powMaxBits = 15, 17
)

// PoWRequiredError asks the caller to solve Challenge and repeat the request with pow "<challenge>:<counter>", where
// SHA-256 of that string starts with Bits zero bits (428 pow_required). Challenges expire after PoWChallengeTTL, are
// bound to the account and work once.
type PoWRequiredError struct {
	Challenge string
	Bits      int
}

func (e *PoWRequiredError) Error() string { return "iam: proof of work required" }

// powKeyFrom derives the challenge MAC key from ADNEK_SECRET_KEY; without one a random key per process (challenges
// then work only on the process that issued them, so replicas need ADNEK_SECRET_KEY).
func powKeyFrom(secret []byte) []byte {
	if len(secret) > 0 {
		if k, err := hkdf.Key(sha256.New, secret, nil, "adnek pow v1", 32); err == nil {
			return k
		}
	}
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	return k
}

// powKey is the account key of the proof-of-work counter; it counts unknown addresses too, so pow_required does not
// reveal whether an account exists.
func powKey(email string) string { return "acct:" + email }

func powBits(failures int) int {
	return min(powMinBits+(failures-PoWFreeFailures)/PoWFreeFailures, powMaxBits)
}

func (s *Service) powMAC(body, email string) string {
	m := hmac.New(sha256.New, s.powKey)
	m.Write([]byte(body + "|" + email))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:16])
}

// challenge issues a challenge for email: "1.<expiry unix>.<bits>.<nonce>.<mac>" (no ':' in it).
func (s *Service) challenge(email string, bits int, now time.Time) *PoWRequiredError {
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	body := "1." + strconv.FormatInt(now.Add(PoWChallengeTTL).Unix(), 10) + "." + strconv.Itoa(bits) + "." +
		base64.RawURLEncoding.EncodeToString(nonce)
	return &PoWRequiredError{Challenge: body + "." + s.powMAC(body, email), Bits: bits}
}

// checkPoW accepts pow if it solves an unexpired, unused challenge for email of at least the difficulty failures ask
// for; otherwise it returns a fresh challenge. The MAC makes verification stateless; powUsed (shared through Valkey
// like the limits) refuses a second use of a nonce.
func (s *Service) checkPoW(email, pow string, failures int, now time.Time) error {
	need := powBits(failures)
	fresh := func() error { return s.challenge(email, need, now) }
	ch, counter, ok := strings.Cut(pow, ":")
	if !ok || len(counter) == 0 || len(counter) > 20 {
		return fresh()
	}
	f := strings.Split(ch, ".")
	if len(f) != 5 || f[0] != "1" {
		return fresh()
	}
	body := strings.Join(f[:4], ".")
	exp, err1 := strconv.ParseInt(f[1], 10, 64)
	n, err2 := strconv.Atoi(f[2])
	if err1 != nil || err2 != nil || !hmac.Equal([]byte(f[4]), []byte(s.powMAC(body, email))) ||
		now.Unix() >= exp || n < need || !leadingZeros(sha256.Sum256([]byte(pow)), n) {
		return fresh()
	}
	if _, ok := s.powUsed.Take(f[3], 1, now); !ok {
		return fresh()
	}
	return nil
}

func leadingZeros(sum [32]byte, n int) bool {
	z := 0
	for _, b := range sum {
		if b != 0 {
			z += bits.LeadingZeros8(b)
			break
		}
		z += 8
	}
	return z >= n
}

// RequirePoW is the proof-of-work gate of a password reset request for email: nil while the account has fewer than
// PoWFreeFailures failed passwords in PoWWindow or pow solves a fresh challenge, else *PoWRequiredError. It counts
// nothing.
func (s *Service) RequirePoW(email, pow string) error {
	now := s.now()
	email = strings.ToLower(strings.TrimSpace(email))
	n := s.loginPoW.Count(powKey(email), now)
	if n < PoWFreeFailures {
		return nil
	}
	return s.checkPoW(email, pow, n, now)
}
