package collector

import (
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

// The cookieless salt follows the site's local date: a New York visitor at 10:00 and at 20:00 local time (01:00 UTC
// the next day) is one visitor; after local midnight it is a new one. Members of a group that shares cookieless ids
// rotate at midnight in the group's zone (its member with the lowest site id), also when their own zone differs.
func TestSaltFollowsLocalDay(t *testing.T) {
	h := newHarness(t)
	h.mux = http.NewServeMux()
	group := &sites.GroupIdentity{ID: 4, GroupSharing: sites.GroupSharing{Cookieless: true}, Timezone: "America/New_York"}
	New(Options{
		Sites: fakeSites{
			1: {ID: 1, OrgID: 9, Timezone: "America/New_York"},
			2: {ID: 2, OrgID: 9, Timezone: "Europe/Berlin", Group: group},
			3: {ID: 3, OrgID: 9, Timezone: "America/New_York", Group: group},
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

	// Group: Berlin member at 02:00 Berlin (Mar 5) is still Mar 4 in New York, the group's zone.
	ny := send(3, utc(4, 15, 0))
	if berlin := send(2, utc(5, 1, 0)); berlin != ny {
		t.Error("group members must share the id over the group's local day")
	}
	if next := send(2, utc(5, 5, 0)); next == ny {
		t.Error("group ids must rotate at the group's midnight")
	}
}

// AttachGroups gives a group the zone of its member with the lowest site id.
func TestGroupTimezone(t *testing.T) {
	list := []sites.Site{{ID: 9, OrgID: 1, Timezone: "Europe/Berlin"}, {ID: 3, OrgID: 1, Timezone: "Asia/Tokyo"}, {ID: 5, OrgID: 1}}
	sites.AttachGroups(list, []sites.Group{{ID: 1, OrgID: 1, SiteIDs: []uint32{9, 3, 5}, Sharing: sites.GroupSharing{Cookieless: true}}})
	for _, s := range list {
		if s.Group == nil || s.Group.Timezone != "Asia/Tokyo" {
			t.Fatalf("site %d: group %+v, want zone Asia/Tokyo", s.ID, s.Group)
		}
	}
}

// A request with several events gets event ids derived from the request: resending it (after a 503 in the middle of
// publishing) repeats the ids, so JetStream's duplicate window drops the resent events. Single events keep random ids
// (two identical pageviews of a reload are two pageviews).
func TestBatchEventIDsDeterministic(t *testing.T) {
	h := newHarness(t)
	batch := "[" + pageview + "," + pageview + "]"
	ids := func(body string, n int) []string {
		t.Helper()
		before := len(h.pub.evs)
		if rec := h.do(http.MethodPost, body, nil); rec.Code != http.StatusAccepted {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		var out []string
		for _, ev := range h.pub.evs[before:] {
			out = append(out, ev.EventID.String())
		}
		if len(out) != n {
			t.Fatalf("published %d, want %d", len(out), n)
		}
		return out
	}
	a, b := ids(batch, 2), ids(batch, 2)
	if a[0] != b[0] || a[1] != b[1] {
		t.Errorf("resent batch must repeat its ids: %v %v", a, b)
	}
	if a[0] == a[1] {
		t.Error("events of one batch need distinct ids")
	}
	if c := ids("["+pageview+`,{"site":1,"type":"pageview","url":"https://shop.de/other"}]`, 2); c[0] == a[0] {
		t.Error("another request must get other ids")
	}
	if s1, s2 := ids(pageview, 1), ids(pageview, 1); s1[0] == s2[0] {
		t.Error("single events must keep random ids")
	}
}
