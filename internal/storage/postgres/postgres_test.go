package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"regexp"
	"strings"
	"testing"
	"time"
)

var tokenRe = regexp.MustCompile(`^adk_[A-Za-z0-9_-]{43}$`)

func TestNewToken(t *testing.T) {
	p1, h1, err := newToken()
	if err != nil {
		t.Fatal(err)
	}
	p2, _, err := newToken()
	if err != nil {
		t.Fatal(err)
	}
	if !tokenRe.MatchString(p1) || len(p1) != tokenLen {
		t.Errorf("token %q does not match format", p1)
	}
	if p1 == p2 {
		t.Error("tokens not unique")
	}
	sum := sha256.Sum256([]byte(p1))
	if h1 != hex.EncodeToString(sum[:]) || h1 != hashToken(p1) || len(h1) != 64 {
		t.Errorf("hash %q is not sha256 hex of the plaintext", h1)
	}
	if strings.Contains(h1, p1[len(tokenPrefix):]) {
		t.Error("hash contains plaintext")
	}
}

func TestLookupAPITokenRejectsMalformedWithoutDB(t *testing.T) {
	db := &DB{} // nil pool: any DB access would panic
	for _, tok := range []string{"", "adk_", "xyz_" + strings.Repeat("a", 43), "adk_" + strings.Repeat("a", 42), "adk_" + strings.Repeat("a", 44)} {
		if _, err := db.LookupAPIToken(context.Background(), tok); !errors.Is(err, ErrNotFound) {
			t.Errorf("LookupAPIToken(%q) err=%v, want ErrNotFound", tok, err)
		}
	}
}

func TestUTCDate(t *testing.T) {
	berlin := time.FixedZone("CET", 3600)
	for _, tc := range []struct {
		in   time.Time
		want string
	}{
		{time.Date(2026, 1, 1, 0, 30, 0, 0, berlin), "2025-12-31"},
		{time.Date(2026, 1, 1, 23, 59, 0, 0, time.UTC), "2026-01-01"},
		{time.Date(2026, 6, 15, 12, 0, 0, 5, time.UTC), "2026-06-15"},
	} {
		got := utcDate(tc.in)
		if got.Format(time.DateOnly) != tc.want || got.Location() != time.UTC || !got.Equal(got.Truncate(24*time.Hour)) {
			t.Errorf("utcDate(%v)=%v, want %s 00:00 UTC", tc.in, got, tc.want)
		}
	}
}

func TestDBID(t *testing.T) {
	if id, err := dbID(42); err != nil || id != 42 {
		t.Errorf("dbID(42)=%d,%v", id, err)
	}
	if _, err := dbID(math.MaxInt32 + 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("dbID(overflow) err=%v, want ErrNotFound", err)
	}
}

func TestOpenInvalidURLDoesNotLeakPassword(t *testing.T) {
	_, err := Open(context.Background(), "postgres://u:secret@localhost:5432/db?sslmode=bogus")
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("error leaks password: %v", err)
	}
}
