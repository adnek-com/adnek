package benchdata

import (
	"math"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/event"
)

var testSites = []Site{{ID: 1, OrgID: 7, Domain: "shop.example"}, {ID: 2, OrgID: 7, Domain: "blog.example"}}

func TestDeterministic(t *testing.T) {
	a, b, c := New(42, testSites, nil), New(42, testSites, nil), New(43, testSites, nil)
	same := true
	for range 1000 {
		va, vb, vc := a.Visit(), b.Visit(), c.Visit()
		if !reflect.DeepEqual(va, vb) {
			t.Fatalf("same seed, different visits:\n%+v\n%+v", va, vb)
		}
		same = same && reflect.DeepEqual(va, vc)
	}
	if same {
		t.Fatal("different seeds produced identical visits")
	}
}

func TestDistributions(t *testing.T) {
	const n = 100_000
	g := New(1, testSites, []float64{3, 1})
	var actions, single, site1, direct, returning int
	types := map[string]int{}
	seen := map[[2]string]bool{}
	markers := []string{"bot", "crawler", "spider", "headless", "preview", "curl", "wget", "python-requests"}
	for range n {
		v := g.Visit()
		if len(v.Actions) < 1 || len(v.Actions) > 8 {
			t.Fatalf("visit with %d actions", len(v.Actions))
		}
		if v.Actions[0].Type != event.TypePageview || v.Actions[0].Offset != 0 {
			t.Fatalf("visit must start with a pageview at offset 0: %+v", v.Actions[0])
		}
		actions += len(v.Actions)
		if len(v.Actions) == 1 {
			single++
		}
		if v.Site.ID == 1 {
			site1++
		}
		if v.Referrer == "" && v.UTM == "" {
			direct++
		}
		k := [2]string{v.IP.String(), v.UA}
		if seen[k] {
			returning++
		}
		seen[k] = true
		for i, a := range v.Actions {
			types[a.Type]++
			if u, err := url.Parse(v.URL(i)); err != nil || u.Scheme != "https" || u.Host != v.Site.Domain {
				t.Fatalf("bad url %q", v.URL(i))
			}
			if i > 0 && a.Offset <= v.Actions[i-1].Offset {
				t.Fatal("offsets must increase")
			}
		}
		for _, m := range markers {
			if strings.Contains(strings.ToLower(v.UA), m) {
				t.Fatalf("user agent %q contains bot marker %q", v.UA, m)
			}
		}
	}
	near := func(name string, got, want, tol float64) {
		t.Helper()
		if math.Abs(got-want) > tol {
			t.Errorf("%s = %.3f, want %.3f ± %.3f", name, got, want, tol)
		}
	}
	near("actions per visit", float64(actions)/n, 2.72, 0.03)
	near("single-action share", float64(single)/n, 0.40, 0.01)
	near("site 1 share", float64(site1)/n, 0.75, 0.01)
	near("direct share", float64(direct)/n, 30.0/96, 0.01)
	near("returning share", float64(returning)/n, ReturnShare, 0.01)
	// Non-landing actions are pageviews 78 % of the time.
	near("pageview share", float64(types[event.TypePageview])/float64(actions), (1+1.72*0.78)/2.72, 0.01)
}

func TestEvents(t *testing.T) {
	dev, err := Devices()
	if err != nil {
		t.Fatal(err)
	}
	for ua, d := range dev {
		if d.Type == "bot" || d.Browser == "" || d.Browser == "Other" {
			t.Errorf("user agent parsed badly: %q -> %+v", ua, d)
		}
	}
	g := New(5, testSites, nil)
	start := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	channels := map[string]int{}
	for range 5000 {
		v := g.Visit()
		evs := g.Events(&v, start, VisitorID(&v, 1), dev, nil)
		if len(evs) != len(v.Actions) {
			t.Fatalf("%d rows for %d actions", len(evs), len(v.Actions))
		}
		first := evs[0]
		channels[first.Channel]++
		for i, e := range evs {
			if e.SessionID != first.SessionID || e.Channel != first.Channel || e.EntryPath != v.Actions[0].Path ||
				e.UTMSource != first.UTMSource || e.Country != first.Country || e.VisitorID != first.VisitorID {
				t.Fatalf("row %d does not share the visit-level fields: %+v vs %+v", i, e, first)
			}
			if e.OrgID != 7 || e.Host != v.Site.Domain || e.Path != v.Actions[i].Path || e.EventID == first.EventID && i > 0 {
				t.Fatalf("bad row %+v", e)
			}
		}
	}
	for _, ch := range []string{"direct", "search", "social", "ai_assistant", "campaign", "email", "other_websites"} {
		if channels[ch] == 0 {
			t.Errorf("channel %s never generated (got %v)", ch, channels)
		}
	}
}
