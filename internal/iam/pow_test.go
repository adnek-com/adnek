package iam

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestProofOfWork(t *testing.T) {
	s, err := New(nil, Config{SecretKey: bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	s.SetNow(func() time.Time { return now })
	const email = "owner@example.com"
	for range PoWFreeFailures - 1 {
		s.loginPoW.Add(powKey(email), now)
	}
	if err := s.RequirePoW(email, ""); err != nil {
		t.Fatalf("below the threshold: %v", err)
	}
	s.loginPoW.Add(powKey(email), now)
	var pw *PoWRequiredError
	if err := s.RequirePoW(" Owner@Example.com ", ""); !errors.As(err, &pw) || pw.Bits != powMinBits || strings.Contains(pw.Challenge, ":") {
		t.Fatalf("at the threshold: %v %+v", err, pw)
	}
	sol := SolvePoW(pw)
	if err := s.RequirePoW("other@example.com", sol); err != nil {
		t.Fatalf("other account needs none: %v", err)
	}
	for range PoWFreeFailures {
		s.loginPoW.Add(powKey("other@example.com"), now)
	}
	if err := s.RequirePoW("other@example.com", sol); !errors.As(err, new(*PoWRequiredError)) {
		t.Error("a solution is bound to its account")
	}
	f := strings.Split(pw.Challenge, ".")
	f[2] = "1" // an easier difficulty breaks the MAC
	if err := s.RequirePoW(email, SolvePoW(&PoWRequiredError{Challenge: strings.Join(f, "."), Bits: 1})); err == nil {
		t.Error("tampered challenge accepted")
	}
	if err := s.RequirePoW(email, sol); err != nil {
		t.Fatalf("solution rejected: %v", err)
	}
	if err := s.RequirePoW(email, sol); !errors.As(err, new(*PoWRequiredError)) {
		t.Error("a challenge works once")
	}
	// More failures ask for more work, and an old easier challenge no longer counts; at most powMaxBits.
	var easy *PoWRequiredError
	_ = errors.As(s.RequirePoW(email, ""), &easy)
	for range PoWFreeFailures {
		s.loginPoW.Add(powKey(email), now)
	}
	if err := s.RequirePoW(email, SolvePoW(easy)); !errors.As(err, &pw) || pw.Bits != powMinBits+1 {
		t.Errorf("after 20 failures: %v %+v", err, pw)
	}
	if powBits(1000) != powMaxBits {
		t.Errorf("powBits(1000) = %d", powBits(1000))
	}
	sol = SolvePoW(pw)
	now = now.Add(PoWChallengeTTL)
	if err := s.RequirePoW(email, sol); !errors.As(err, new(*PoWRequiredError)) {
		t.Error("expired challenge accepted")
	}
}
