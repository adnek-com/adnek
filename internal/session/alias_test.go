package session

import (
	"testing"
	"time"
)

func TestMemoryAdopt(t *testing.T) { testAdopt(t, NewMemory(30*time.Minute, 0)) }

// testAdopt: a consented visitor (to) continues the live cookieless visit (from) of the same request, keeping its
// session and attribution; a live visit of its own, or a cookieless visit that has ended, is left alone.
func testAdopt(t *testing.T, s Store) {
	t.Helper()
	ctx := t.Context()
	t0 := time.Now()
	land, err := s.Session(ctx, 9, 1, t0, Attribution{Channel: "campaign", UTMCampaign: "spring", EntryPath: "/"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Adopt(ctx, 9, 1, 2, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	next, err := s.Session(ctx, 9, 2, t0.Add(time.Minute), Attribution{Channel: "direct", EntryPath: "/pricing"})
	if err != nil {
		t.Fatal(err)
	}
	if next.ID != land.ID || next.UTMCampaign != "spring" || next.EntryPath != "/" {
		t.Errorf("adopted visit = %+v, want session %d with campaign spring, entry /", next, land.ID)
	}

	// to has a live visit: kept.
	own, _ := s.Session(ctx, 9, 4, t0, Attribution{Channel: "search"})
	_ = s.Adopt(ctx, 9, 1, 4, t0.Add(time.Minute))
	if got, _ := s.Session(ctx, 9, 4, t0.Add(time.Minute), Attribution{}); got.ID != own.ID || got.Channel != "search" {
		t.Errorf("live visit replaced: %+v, want %+v", got, own)
	}
	// from's visit has ended: nothing to continue.
	_ = s.Adopt(ctx, 9, 1, 5, t0.Add(2*time.Hour))
	if got, _ := s.Session(ctx, 9, 5, t0.Add(2*time.Hour), Attribution{Channel: "direct"}); got.ID == land.ID {
		t.Errorf("ended visit adopted: %+v", got)
	}
	// Unknown from: no-op.
	if err := s.Adopt(ctx, 9, 99, 6, t0); err != nil {
		t.Fatal(err)
	}
}
