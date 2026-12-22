package collector

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

// The cookieless salt follows the site's local date: a New York visitor at 10:00 and at 20:00 local time (01:00 UTC
// the next day) is one visitor; after local midnight it is a new one. Sites that share cookieless ids across the org
// rotate at midnight in the shared zone (the included site with the lowest site id), also when their own zone differs.
func TestSaltFollowsLocalDay(t *testing.T) {
	h := newHarness(t)
	h.mux = http.NewServeMux()
	shared := &sites.CrossSiteIdentity{OrgID: 9, CrossSiteVisitors: sites.CrossSiteVisitors{Cookieless: true}, Timezone: "America/New_York"}
	New(Options{
		Sites: fakeSites{
			1: {ID: 1, OrgID: 9, Timezone: "America/New_York"},
			2: {ID: 2, OrgID: 9, Timezone: "Europe/Berlin", Identity: shared},
			3: {ID: 3, OrgID: 9, Timezone: "America/New_York", Identity: shared},
		},
		Salts: h.salts, Publisher: h.pub, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return h.now },
	}).Routes(h.mux)
	send := func(site int, at time.Time) uint64 {
		t.Helper()
		h.now = at
		body := `{"site":` + strconv.Itoa(site) + `,"type":"pageview","url":"https://a.example/"}`
		if rec := h.do(http.MethodPost, body, nil); rec.Code != http.StatusAccepted {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		return h.last().VisitorID
	}
	utc := func(d, hh, mm int) time.Time { return time.Date(2026, 3, d, hh, mm, 0, 0, time.UTC) }

	morning := send(1, utc(4, 15, 0)) // Mar 4, 10:00 EST
	if evening := send(1, utc(5, 1, 0)); evening != morning {
		t.Error("20:00 local (after UTC midnight) must keep the id of 10:00 local the same day")
	}
	if late := send(1, utc(5, 4, 59)); late != morning {
		t.Error("23:59 local must keep the id")
	}
	if next := send(1, utc(5, 5, 0)); next == morning {
		t.Error("the id must rotate at local midnight")
	}
	// DST: Mar 8 is 23 hours long in New York (EST until 02:00, then EDT).
	early := send(1, utc(8, 5, 30)) // 00:30 EST
	if last := send(1, utc(9, 3, 59)); last != early {
		t.Error("the whole 23-hour local day must keep one id")
	}
	if next := send(1, utc(9, 4, 0)); next == early {
		t.Error("the id must rotate at midnight EDT")
	}

	// Shared: Berlin site at 02:00 Berlin (Mar 5) is still Mar 4 in New York, the shared zone.
	ny := send(3, utc(4, 15, 0))
	if berlin := send(2, utc(5, 1, 0)); berlin != ny {
		t.Error("included sites must share the id over the shared local day")
	}
	if next := send(2, utc(5, 5, 0)); next == ny {
		t.Error("shared ids must rotate at the shared midnight")
	}
}

// AttachCrossSite gives the shared ids the zone of the included site with the lowest site id.
func TestCrossSiteTimezone(t *testing.T) {
	list := []sites.Site{{ID: 9, OrgID: 1, Timezone: "Europe/Berlin", CrossSite: true}, {ID: 3, OrgID: 1, Timezone: "Asia/Tokyo", CrossSite: true},
		{ID: 5, OrgID: 1, CrossSite: true}, {ID: 2, OrgID: 1, Timezone: "America/Lima"}} // 2 is not included
	sites.AttachCrossSite(list, map[uint32]sites.CrossSiteVisitors{1: {Cookieless: true}})
	for _, s := range list[:3] {
		if s.Identity == nil || s.Identity.Timezone != "Asia/Tokyo" {
			t.Fatalf("site %d: identity %+v, want zone Asia/Tokyo", s.ID, s.Identity)
		}
	}
	if list[3].Identity != nil {
		t.Error("a site that is not included must keep its own ids")
	}
}

type blockingSalts struct {
	slow    time.Time
	release chan struct{}
	calls   atomic.Int32
}

func (b *blockingSalts) DailySalt(_ context.Context, day time.Time) ([]byte, error) {
	b.calls.Add(1)
	if day.Equal(b.slow) {
		<-b.release
		return nil, errors.New("db down")
	}
	return []byte("salt"), nil
}

// ING-6: a slow salt load of one date does not hold the cached dates' requests, and a failed load is not retried by
// every waiting request (one load per date at a time, its error kept for saltRetry).
func TestSaltLoadOutsideLock(t *testing.T) {
	d1, d2 := time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC), time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC)
	salts := &blockingSalts{slow: d2, release: make(chan struct{})}
	c := New(Options{Salts: salts, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if _, err := c.dailySalt(context.Background(), d1); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() { _, _ = c.dailySalt(context.Background(), d2) })
	}
	done := make(chan struct{})
	go func() { _, _ = c.dailySalt(context.Background(), d1); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a cached date waited for another date's load")
	}
	close(salts.release)
	wg.Wait()
	if _, err := c.dailySalt(context.Background(), d2); err == nil {
		t.Error("the failure is not kept")
	}
	if n := salts.calls.Load(); n > 3 { // d1, then d2 once (at most once more if a waiter came after the load)
		t.Errorf("%d salt loads, want one per date", n)
	}
}
