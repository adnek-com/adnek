package semantic

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

func TestIDKeys(t *testing.T) {
	k, err := newIDKeys([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	ref := keyRef{ID: 0xdeadbeefcafe, Day: day, Persistent: true}
	key := k.encode(keyVisitor, 7, ref)
	if len(key) != 22 || strings.Contains(key, "deadbeef") {
		t.Fatalf("key %q: want 22 opaque characters", key)
	}
	if got, ok := k.decode(keyVisitor, 7, key); !ok || got != ref {
		t.Errorf("round trip = %+v %v, want %+v", got, ok, ref)
	}
	if k.encode(keyVisitor, 7, ref) != key {
		t.Error("keys must be deterministic")
	}
	if _, ok := k.decode(keyVisitor, 8, key); ok {
		t.Error("a key must not resolve on another site")
	}
	if _, ok := k.decode(keyVisit, 7, key); ok {
		t.Error("a visitor key must not resolve as a visit key")
	}
	other, _ := newIDKeys([]byte("another secret of thirty-two b.."))
	if _, ok := other.decode(keyVisitor, 7, key); ok {
		t.Error("a key must not resolve under another secret")
	}
	for _, bad := range []string{"", "x", strings.Repeat("A", 22), key[:21], key + "A"} {
		if _, ok := k.decode(keyVisitor, 7, bad); ok {
			t.Errorf("decode(%q) accepted", bad)
		}
	}
}

func TestVisitConds(t *testing.T) {
	c := DefaultCatalog()
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	conds, args, err := c.visitConds(1, 2, start, start.Add(24*time.Hour), []Filter{
		{Dimension: "country", Op: "eq", Values: []string{"DE"}},
		{Dimension: "page", Op: "eq", Values: []string{"/pricing"}},
		{Dimension: "event_name", Op: "neq", Values: []string{"spam"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"country = ?",
		"session_id IN (SELECT session_id FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND type = 'pageview' AND path = ?)",
		"session_id NOT IN (SELECT session_id FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND name = ?)",
	}
	if strings.Join(conds, "\n") != strings.Join(want, "\n") {
		t.Errorf("conds =\n%s", strings.Join(conds, "\n"))
	}
	if len(args) != 1+5+5 || args[0] != "DE" || args[5] != "/pricing" || args[10] != "spam" {
		t.Errorf("args = %v", args)
	}
	if _, _, err := c.visitConds(1, 2, start, start, []Filter{{Dimension: "nope", Op: "eq", Values: []string{"x"}}}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("unknown dimension: err = %v", err)
	}
}

func TestTimelineAndGoals(t *testing.T) {
	t0 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	as := []VisitAction{{TS: t0}, {TS: t0.Add(10 * time.Second), Type: "exception"}, {TS: t0.Add(42 * time.Second)}, {TS: t0.Add(45 * time.Second)}}
	timeline(as)
	// The exception has no duration and does not cut the page before it short.
	if as[1].Offset != 10 || as[1].Duration != nil || as[2].Offset != 42 || *as[0].Duration != 42 || *as[2].Duration != 3 || as[3].Duration != nil {
		t.Errorf("timeline = %+v", as)
	}
	v := 49.0
	goals := map[int64]sites.Goal{1: {ID: 1, Name: "Signup", Value: &v}, 2: {ID: 2, Name: "Newsletter"}}
	got, rev := visitGoals([]int64{2, 1, 99}, goals)
	if len(got) != 2 || got[0].Name != "Signup" || got[1].Name != "Newsletter" || rev == nil || *rev != 49 {
		t.Errorf("goals = %+v, revenue %v", got, rev)
	}
	if _, rev := visitGoals([]int64{2}, goals); rev != nil {
		t.Error("revenue without valued goals must be null")
	}
}

func TestProfileAggregates(t *testing.T) {
	t0 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	r := 10.0
	list := []Visit{ // newest first
		{Start: t0.Add(2 * time.Hour), End: t0.Add(3 * time.Hour), Duration: 3600, Actions: 4, DeviceType: "mobile", Browser: "Safari",
			OS: "iOS", Country: "DE", City: "Berlin", Goals: []VisitGoal{{ID: 1, Name: "Signup"}}, GoalRevenue: &r, Orders: 1, OrderRevenue: 99.5},
		{Start: t0, End: t0.Add(time.Minute), Duration: 60, Actions: 2, DeviceType: "mobile", Browser: "Safari", OS: "iOS", Country: "DE", City: "Hamburg"},
	}
	p := &ProfileSummary{}
	profileAggregates(p, list)
	if p.VisitCount != 2 || p.Actions != 6 || p.Duration != 3660 || !p.FirstSeen.Equal(t0) || !p.LastSeen.Equal(t0.Add(3*time.Hour)) {
		t.Errorf("totals = %+v", p)
	}
	if len(p.Devices) != 1 || p.Devices[0].Visits != 2 || len(p.Locations) != 2 || len(p.Goals) != 1 || p.Goals[0].Conversions != 1 ||
		p.GoalRevenue == nil || *p.GoalRevenue != 10 || p.Orders != 1 || p.OrderRevenue != 99.5 {
		t.Errorf("lists = %+v %+v %+v %v %d %v", p.Devices, p.Locations, p.Goals, p.GoalRevenue, p.Orders, p.OrderRevenue)
	}
}
