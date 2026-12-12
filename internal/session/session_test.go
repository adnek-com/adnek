package session

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

var _ Store = (*Memory)(nil)
var _ Store = (*Valkey)(nil)

// testAttribution checks the behaviour every Store shares (timeout 30m): attribution and event-time
// expiry, with all calls processed back to back.
func testAttribution(t *testing.T, s Store, visitorID uint64) {
	t.Helper()
	google := Attribution{Channel: "search", Referrer: "https://google.com/", ReferrerHost: "google.com", EntryPath: "/"}
	internal := Attribution{Channel: "website", ReferrerHost: "example.com", EntryPath: "/pricing"}
	spring := Attribution{Channel: "campaign", UTMSource: "newsletter", UTMMedium: "email", UTMCampaign: "spring", EntryPath: "/promo"}
	springAgain := spring
	springAgain.EntryPath, springAgain.UTMContent = "/promo/b", "footer"
	summer := spring
	summer.UTMCampaign = "summer"
	sourceOnly := Attribution{Channel: "campaign", UTMSource: "partner", EntryPath: "/p"}

	direct := Attribution{Channel: "direct", EntryPath: "/back", Country: "DE", DeviceType: "mobile"}

	steps := []struct {
		name      string
		minute    int // event time
		first     Attribution
		wantNew   bool // session differs from the live one
		want      Attribution
		straggler bool // the live session stays the one before this step
	}{
		{"first event stores its attribution", 0, google, true, google, false},
		{"later event gets the stored attribution", 1, internal, false, google, false},
		{"campaign params start a new visit", 2, spring, true, spring, false},
		{"same campaign (other medium/content/path) stays", 3, springAgain, false, spring, false},
		{"event without campaign params stays", 4, internal, false, spring, false},
		{"different utm_campaign starts a new visit", 5, summer, true, summer, false},
		{"different utm_source alone starts a new visit", 6, sourceOnly, true, sourceOnly, false},
		{"empty attribution stays", 7, Attribution{}, false, sourceOnly, false},
		{"late campaign event does not replace the live session", 6, spring, false, sourceOnly, false},
		{"late event 2h older gets its own session", 8 - 120, internal, true, internal, true},
		{"live session is unchanged after the straggler", 9, Attribution{}, false, sourceOnly, false},
		{"2h gap in event time starts a new visit, processed right away", 9 + 120, direct, true, direct, false},
		{"the new visit keeps its first event's geo and device", 9 + 121, Attribution{Country: "FR", DeviceType: "desktop"}, false, direct, false},
	}
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	var live uint64
	for _, st := range steps {
		got, err := s.Session(t.Context(), 1, visitorID, t0.Add(time.Duration(st.minute)*time.Minute), st.first)
		if err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		if got.ID == 0 {
			t.Fatalf("%s: session id must not be 0", st.name)
		}
		if isNew := got.ID != live; isNew != st.wantNew {
			t.Errorf("%s: new session = %v, want %v", st.name, isNew, st.wantNew)
		}
		if got.Attribution != st.want {
			t.Errorf("%s: attribution = %+v, want %+v", st.name, got.Attribution, st.want)
		}
		if !st.straggler {
			live = got.ID
		}
	}
}

func TestMemoryAttribution(t *testing.T) { testAttribution(t, NewMemory(30*time.Minute, 0), 1) }

func TestMemory(t *testing.T) {
	ctx := context.Background()
	s := NewMemory(30*time.Minute, 0)
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	id := func(site uint32, at time.Time) uint64 {
		got, _ := s.Session(ctx, site, 100, at, Attribution{})
		return got.ID
	}

	a := id(1, t0)
	if a == 0 {
		t.Fatal("session id must not be 0")
	}
	if b := id(1, t0.Add(29*time.Minute)); b != a {
		t.Fatalf("within timeout: got new session %d, want %d", b, a)
	}
	// Sliding: 29m after the last event is still the same session (58m after the first).
	if b := id(1, t0.Add(58*time.Minute)); b != a {
		t.Fatal("expiry must slide with activity")
	}
	// Out-of-order (older, within the timeout) event stays in the session and does not move expiry back.
	if b := id(1, t0.Add(40*time.Minute)); b != a {
		t.Fatal("older event must join the current session")
	}
	if b := id(1, t0.Add(10*time.Minute)); b == a || b == 0 {
		t.Fatal("event older than the timeout must not join the current session")
	}
	if b := id(1, t0.Add(87*time.Minute)); b != a {
		t.Fatal("a straggler must not replace the current session")
	}
	if b := id(2, t0); b == a {
		t.Fatal("other site must get its own session")
	}
	// After the timeout the new session stores the new event's attribution.
	later := Attribution{Channel: "direct", EntryPath: "/later"}
	c, _ := s.Session(ctx, 1, 100, t0.Add(87*time.Minute+31*time.Minute), later)
	if c.ID == a || c.ID == 0 || c.Attribution != later {
		t.Fatalf("after timeout: got %+v, want new non-zero id with %+v", c, later)
	}

	// Sweep drops expired entries.
	_ = id(9, t0.Add(10*time.Hour))
	s.mu.Lock()
	n := len(s.m)
	s.mu.Unlock()
	if n != 1 {
		t.Fatalf("after sweep: %d entries, want 1", n)
	}
}

// Expired visitors leave the map within timeout/4 of event time, and the cap evicts the longest idle first.
func TestMemoryBounds(t *testing.T) {
	ctx := context.Background()
	s := NewMemory(40*time.Minute, 0)
	s.maxEntries = 100
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	size := func() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.m) }
	for v := range uint64(50) { // 50 visitors, one per minute
		_, _ = s.Session(ctx, 1, v, t0.Add(time.Duration(v)*time.Minute), Attribution{})
	}
	// At minute 60 (sweep due: last one ran at minute 0+…): visitors idle > 40m (minutes 0–19) are gone.
	_, _ = s.Session(ctx, 1, 999, t0.Add(60*time.Minute), Attribution{})
	if n := size(); n > 31+10 { // 30 live + new one, plus at most timeout/4 = 10 minutes of not yet swept ones
		t.Fatalf("after sweep: %d entries, want <= 41", n)
	}

	// Fill to the cap within one minute: the oldest-idle visitors are evicted, the newest survive.
	at := t0.Add(61 * time.Minute)
	for v := range uint64(200) {
		_, _ = s.Session(ctx, 2, v, at.Add(time.Duration(v)*time.Millisecond), Attribution{})
	}
	if n := size(); n > 100 {
		t.Fatalf("%d entries, want <= cap 100", n)
	}
	s.mu.Lock()
	_, newest := s.m[memKey{2, 199}]
	_, oldest := s.m[memKey{1, 20}]
	s.mu.Unlock()
	if !newest || oldest {
		t.Errorf("newest kept = %v (want true), oldest idle kept = %v (want false)", newest, oldest)
	}
}

func TestMemoryConcurrent(t *testing.T) {
	s := NewMemory(time.Minute, 0)
	at := time.Now()
	ids := make([]uint64, 64)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			got, _ := s.Session(context.Background(), 1, 7, at, Attribution{})
			ids[i] = got.ID
		})
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("concurrent calls returned different sessions: %v", ids)
		}
	}
}

func TestDecode(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		wantOK bool
		want   Session
	}{
		{`{"id":18446744073709551615,"attribution":{"ch":"search","rh":"google.com","ep":"/"}}`, true,
			Session{ID: 18446744073709551615, Attribution: Attribution{Channel: "search", ReferrerHost: "google.com", EntryPath: "/"}}},
		{`{"id":7}`, true, Session{ID: 7}},
		{`{"id":7,"attribution":{"co":"DE"},"l":1767225600000}`, true, Session{ID: 7, Attribution: Attribution{Country: "DE"}}},
		{"1234567", false, Session{}}, // pre-attribution plain id
		{`{"id":0}`, false, Session{}},
		{"", false, Session{}},
	} {
		got, ok := decode(tc.raw)
		if ok != tc.wantOK || (ok && got.Session != tc.want) {
			t.Errorf("decode(%q) = %+v, %v; want %+v, %v", tc.raw, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestValkeyHelpers(t *testing.T) {
	if got := valkeyKey(12, 18446744073709551615); got != "adnek:s:12:18446744073709551615" {
		t.Errorf("key = %q", got)
	}
	if _, err := NewValkey("redis://localhost:6379", time.Millisecond); err == nil {
		t.Error("want error for sub-second timeout")
	}
	if _, err := NewValkey("://bad", time.Minute); err == nil {
		t.Error("want error for bad url")
	}
}

func TestPack(t *testing.T) {
	a := Attribution{Channel: "search", Referrer: "https://example.com/" + strings.Repeat("x", 300), UTMTerm: "a\x00b",
		Country: "DE", Language: "de-DE"}
	if got := unpack(pack(a)); got != a {
		t.Errorf("round trip = %+v", got)
	}
	if got := unpack(pack(Attribution{})); got != (Attribution{}) {
		t.Errorf("empty round trip = %+v", got)
	}
}

// Visitor-supplied attribution is stored bounded (H1): a 2 KB referrer and long path/UTM values cannot inflate
// an entry, and a cut UTM value still matches its own visit (no new visit per event).
func TestMemoryBoundsAttribution(t *testing.T) {
	s := NewMemory(30*time.Minute, 0)
	long := Attribution{
		Referrer: "https://" + strings.Repeat("r", 2040), ReferrerHost: strings.Repeat("h", 300),
		UTMSource: strings.Repeat("s", 400), UTMCampaign: strings.Repeat("c", 500) + "é",
		EntryPath: "/" + strings.Repeat("p", 1500), Language: strings.Repeat("l", 100),
	}
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	a, _ := s.Session(t.Context(), 1, 1, t0, long)
	b, _ := s.Session(t.Context(), 1, 1, t0.Add(time.Minute), long)
	if a.ID != b.ID {
		t.Error("the same long campaign must stay in its visit")
	}
	if len(a.Referrer) != 256 || len(a.ReferrerHost) != 253 || len(a.UTMSource) != 256 || len(a.EntryPath) != 512 || len(a.Language) != 35 {
		t.Errorf("stored lengths ref %d rh %d us %d ep %d la %d", len(a.Referrer), len(a.ReferrerHost), len(a.UTMSource), len(a.EntryPath), len(a.Language))
	}
	if !strings.HasPrefix(long.Referrer, a.Referrer) {
		t.Error("truncation must keep the prefix")
	}
	if got := truncate("aé", 2); got != "a" {
		t.Errorf("truncate splits a rune: %q", got)
	}
	s.mu.Lock()
	n := s.bytes
	s.mu.Unlock()
	if n > 2048 {
		t.Errorf("entry accounts %d bytes, want <= 2048", n)
	}
}

// The byte budget evicts the visitors idle the longest, like the entry cap (H1).
func TestMemoryByteBudget(t *testing.T) {
	a := Attribution{Channel: "search", Referrer: "https://" + strings.Repeat("x", 200), EntryPath: "/" + strings.Repeat("p", 300)}
	per := len(pack(a.bounded())) + memEntryOverhead
	s := NewMemory(30*time.Minute, 100*per)
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for v := range uint64(1000) {
		_, _ = s.Session(t.Context(), 1, v, t0.Add(time.Duration(v)*time.Second), a)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bytes > 100*per || len(s.m) > 100 {
		t.Fatalf("%d bytes in %d entries, want <= %d bytes", s.bytes, len(s.m), 100*per)
	}
	sum := 0
	for _, e := range s.m {
		sum += entryBytes(e)
	}
	if sum != s.bytes {
		t.Fatalf("accounted %d bytes, entries hold %d", s.bytes, sum)
	}
	if _, ok := s.m[memKey{1, 999}]; !ok {
		t.Error("newest visitor evicted")
	}
	if _, ok := s.m[memKey{1, 0}]; ok {
		t.Error("longest idle visitor kept")
	}
}

// memEntryOverhead must not underestimate the real heap per entry by much (re-measure after layout changes).
func TestMemoryEntryBytes(t *testing.T) {
	if testing.Short() {
		t.Skip("heap measurement")
	}
	a := Attribution{Channel: "search", Referrer: "https://www.google.com/", ReferrerHost: "www.google.com", EntryPath: "/pricing",
		Country: "DE", City: "Berlin", DeviceType: "desktop", OS: "Windows", OSVersion: "10", Browser: "Chrome", BrowserVersion: "130", Screen: "1920x1080", Language: "de-DE"}
	const n = 200_000
	s := NewMemory(30*time.Minute, 0)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	t0 := time.Now()
	for i := range uint64(n) {
		_, _ = s.Session(t.Context(), 1, i+1, t0, a)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	heap := float64(after.HeapAlloc-before.HeapAlloc) / n
	acc := float64(s.bytes) / n
	runtime.KeepAlive(s)
	t.Logf("heap per entry %.0f B, accounted %.0f B", heap, acc)
	if heap > acc*1.5 {
		t.Errorf("heap per entry %.0f B exceeds the accounted %.0f B by more than 50%%: raise memEntryOverhead", heap, acc)
	}
}
