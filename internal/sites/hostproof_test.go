package sites

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"testing"
)

// A pending tracking host is neither served (host policy, on-demand TLS) nor in the snippet (GAP-1).
func TestPendingTrackingHostNotServed(t *testing.T) {
	pending := Site{ID: 1, OrgID: 7, Domain: "www.example.com", TrackingHost: "t.example.com"}
	verified := Site{ID: 2, OrgID: 8, Domain: "www.example.org", TrackingHost: "t.example.org", TrackingHostVerified: true}
	r := NewRegistry(func(context.Context) ([]Site, error) { return []Site{pending, verified}, nil }, 0, slog.Default())
	if err := r.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.IsTrackingHost("t.example.com") || !r.IsTrackingHost("t.example.org") {
		t.Error("registry serves a pending host or misses a verified one")
	}
	if got := Snippet("https://adnek.example.net", pending, nil, nil); !strings.Contains(got, `src="https://adnek.example.net/adnek.js"`) {
		t.Errorf("pending snippet = %s", got)
	}
}

type proofStore struct {
	due      []HostClaim
	recorded map[string]bool
	taken    string
}

func (s *proofStore) PendingTrackingHosts(context.Context, int) ([]HostClaim, error) {
	return s.due, nil
}

func (s *proofStore) RecordHostProof(_ context.Context, _ uint32, host string, proven bool) error {
	if proven && host == s.taken {
		return ErrTrackingHostTaken
	}
	s.recorded[host] = proven
	return nil
}

func TestHostProofJob(t *testing.T) {
	store := &proofStore{recorded: map[string]bool{}, taken: "t.taken.com", due: []HostClaim{
		{OrgID: 1, Host: "t.example.com", Token: "aaaa"}, {OrgID: 1, Host: "t.missing.com", Token: "bbbb"},
		{OrgID: 2, Host: "t.taken.com", Token: "cccc"}, {OrgID: 3, Host: "t.wrong.com", Token: "dddd"},
	}}
	dns := map[string][]string{
		"_adnek-challenge.t.example.com": {"v=spf1", " adnek-verification=aaaa "},
		"_adnek-challenge.t.taken.com":   {"adnek-verification=cccc"},
		"_adnek-challenge.t.wrong.com":   {"adnek-verification=aaaa"},
	}
	job := &HostProofJob{Store: store, Log: slog.Default(), Lookup: func(_ context.Context, name string) ([]string, error) {
		if v, ok := dns[name]; ok {
			return v, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}}
	if err := job.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"t.example.com": true, "t.missing.com": false, "t.taken.com": false, "t.wrong.com": false}
	for h, v := range want {
		if got, ok := store.recorded[h]; !ok || got != v {
			t.Errorf("%s: recorded %v (%v), want %v", h, got, ok, v)
		}
	}
	if _, err := ProveHost(context.Background(), func(context.Context, string) ([]string, error) {
		return nil, errors.New("timeout")
	}, HostClaim{Host: "x.example.com", Token: "t"}); err == nil {
		t.Error("a failing lookup is no error")
	}
}
