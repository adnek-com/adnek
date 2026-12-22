package collector

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestRecordingUpload(t *testing.T) {
	cnil := sites.DefaultPrivacy()
	cnil.ConsentMode = sites.ConsentCookieless
	pub := &fakePub{}
	mux := http.NewServeMux()
	New(Options{
		Sites: fakeSites{
			1: {ID: 1, OrgID: 9, Domain: "shop.de", Features: "recordings"},
			2: {ID: 2, OrgID: 9, Domain: "shop.de"},                                         // feature off
			3: {ID: 3, OrgID: 9, Domain: "shop.de", Features: "recordings", Privacy: &cnil}, // CNIL: never
		},
		Salts: &fakeSalts{}, Publisher: pub, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC) },
	}).Routes(mux)
	post := func(path, meta, data string, hdr ...string) int {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(meta+"\n"+data))
		req.RemoteAddr = "198.51.100.23:5555"
		req.Header.Set("User-Agent", chromeUA)
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}
	meta := func(site, vid, extra string) string {
		return `{"site":` + site + `,"id":"00112233445566778899aabbccddeeff","vid":"` + vid +
			`","seq":3,"part":0,"parts":2,"start":1772618400000,"end":1772618405000,"url":"https://shop.de/cart?email=x@y.z"` + extra + `}`
	}
	gz := "\x1f\x8bdata"
	for name, c := range map[string]struct {
		code       int
		meta, data string
		hdr        []string
	}{
		"no consent":       {http.StatusForbidden, meta("1", "", ""), gz, nil},
		"feature off":      {http.StatusForbidden, meta("2", "0123456789abcdef", ""), gz, nil},
		"cookieless mode":  {http.StatusForbidden, meta("3", "0123456789abcdef", ""), gz, nil},
		"not gzip":         {http.StatusBadRequest, meta("1", "0123456789abcdef", ""), "plain", nil},
		"foreign host":     {http.StatusAccepted, meta("1", "0123456789abcdef", `,"url":"https://evil.example/"`), gz, nil},
		"do not track":     {http.StatusAccepted, meta("1", "0123456789abcdef", ""), gz, []string{"DNT", "1"}},
		"bad part":         {http.StatusBadRequest, meta("1", "0123456789abcdef", `,"part":2`), gz, nil},
		"malformed header": {http.StatusBadRequest, "{", gz, nil},
	} {
		if got := post("/api/rec", c.meta, c.data, c.hdr...); got != c.code {
			t.Errorf("%s: %d, want %d", name, got, c.code)
		}
	}
	if len(pub.evs) != 0 {
		t.Fatalf("published %d uploads that should be dropped", len(pub.evs))
	}
	if got := post("/r", meta("1", "0123456789abcdef", ""), gz); got != http.StatusAccepted {
		t.Fatalf("accepted upload via the neutral alias: %d", got)
	}
	post("/api/rec", meta("1", "0123456789abcdef", ""), gz) // a retry: same event id (deduplicated by the queue)
	other := meta("1", "fedcba9876543210", "")              // another visitor with the same recorder id
	post("/api/rec", other, gz)
	if len(pub.evs) != 3 {
		t.Fatalf("published %d", len(pub.evs))
	}
	r := pub.evs[0]
	rc := r.Recording
	if r.Type != event.TypeRecording || r.VisitorID != 0x0123456789abcdef || !r.Consent || r.OrgID != 9 ||
		r.URL != "https://shop.de/cart" || rc == nil || rc.Seq != 3 || rc.Parts != 2 || string(rc.Data) != gz {
		t.Fatalf("raw = %+v, chunk = %+v", r, rc)
	}
	if pub.evs[1].EventID != r.EventID || pub.evs[1].Recording.ID != rc.ID {
		t.Error("a retried upload must keep its event and recording id")
	}
	if pub.evs[2].Recording.ID == rc.ID {
		t.Error("another visitor must not join the recording")
	}
}

// The recorder uploads with credentials (the opt-out cookie) and stops on a 403, so the page's origin must be echoed
// with Allow-Credentials when it is one of the site's hosts; any other origin keeps "*" (the browser hides the answer).
func TestRecordingCORS(t *testing.T) {
	mux := http.NewServeMux()
	New(Options{
		Sites: fakeSites{1: {ID: 1, OrgID: 9, Domain: "shop.de", Features: "recordings"}, 2: {ID: 2, OrgID: 9, Domain: "shop.de"}},
		Salts: &fakeSalts{}, Publisher: &fakePub{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC) },
	}).Routes(mux)
	do := func(method, site, origin string) *httptest.ResponseRecorder {
		body := `{"site":` + site + `,"id":"00112233445566778899aabbccddeeff","vid":"0123456789abcdef","seq":0,"part":0,"parts":1,` +
			`"start":1772618400000,"end":1772618405000,"url":"https://www.shop.de/"}` + "\n\x1f\x8bdata"
		req := httptest.NewRequest(method, "/api/rec", strings.NewReader(body))
		req.RemoteAddr = "198.51.100.23:5555"
		req.Header.Set("User-Agent", chromeUA)
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	for name, c := range map[string]struct {
		method, site, origin string
		code                 int
		allow, creds         string
	}{
		"accepted":       {http.MethodPost, "1", "https://www.shop.de", http.StatusAccepted, "https://www.shop.de", "true"},
		"feature off":    {http.MethodPost, "2", "https://shop.de", http.StatusForbidden, "https://shop.de", "true"},
		"foreign origin": {http.MethodPost, "1", "https://evil.example", http.StatusAccepted, "*", ""},
		"preflight":      {http.MethodOptions, "1", "https://www.shop.de", http.StatusNoContent, "https://www.shop.de", "true"},
	} {
		rec := do(c.method, c.site, c.origin)
		if h := rec.Header(); rec.Code != c.code || h.Get("Access-Control-Allow-Origin") != c.allow || h.Get("Access-Control-Allow-Credentials") != c.creds {
			t.Errorf("%s: %d %v", name, rec.Code, h)
		}
	}
}

// A site that requires a key records only uploads with its key: ?key= of data-api, which the recorder keeps.
func TestRecordingUploadKey(t *testing.T) {
	locked := sites.DefaultPrivacy()
	locked.AcceptWithoutKey = false
	pub := &fakePub{}
	mux := http.NewServeMux()
	New(Options{
		Sites: fakeSites{5: {ID: 5, OrgID: 9, Domain: "locked.example", Features: "recordings", Privacy: &locked}},
		Salts: &fakeSalts{}, Publisher: pub, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Credentials: &fakeCreds{used: map[[2]int64]int{}, keys: map[string]sites.Key{
			iam.HashToken(testKey5):       {ID: 21, OrgID: 9, SiteID: 5},
			iam.HashToken(testKey5Origin): {ID: 22, OrgID: 9, SiteID: 5, AllowedOrigins: []string{"https://locked.example"}},
			iam.HashToken(testKey1):       {ID: 23, OrgID: 9, SiteID: 1},
		}},
		Now: func() time.Time { return time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC) },
	}).Routes(mux)
	meta := `{"site":5,"id":"00112233445566778899aabbccddeeff","vid":"0123456789abcdef","seq":0,"part":0,"parts":1,` +
		`"start":1772618400000,"end":1772618405000,"url":"https://locked.example/"}`
	for _, c := range []struct {
		name, query, origin string
		code, published     int
	}{
		{"no key", "", "", http.StatusAccepted, 0},
		{"key of another site", "?key=" + testKey1, "", http.StatusBadRequest, 0},
		{"origin not allowed", "?key=" + testKey5Origin, "https://evil.example", http.StatusAccepted, 0},
		{"key", "?key=" + testKey5, "https://evil.example", http.StatusAccepted, 1},
	} {
		req := httptest.NewRequest(http.MethodPost, "/r"+c.query, strings.NewReader(meta+"\n\x1f\x8bdata"))
		req.RemoteAddr = "198.51.100.23:5555"
		req.Header.Set("User-Agent", chromeUA)
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != c.code || len(pub.evs) != c.published {
			t.Errorf("%s: %d with %d published, want %d with %d", c.name, rec.Code, len(pub.evs), c.code, c.published)
		}
	}
}

// ING-5: recording bytes count per client address, so one source cannot use up a site's daily recording budget.
func TestRecordingBytesPerAddress(t *testing.T) {
	pub := &fakePub{}
	mux := http.NewServeMux()
	New(Options{
		Sites: fakeSites{1: {ID: 1, OrgID: 9, Domain: "shop.de", Features: "recordings"}},
		Salts: &fakeSalts{}, Publisher: pub, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC) },
	}).Routes(mux)
	data := "\x1f\x8b" + strings.Repeat("a", 60<<10)
	post := func(seq int, addr string) int {
		meta := fmt.Sprintf(`{"site":1,"id":"00112233445566778899aabbccddeeff","vid":"0123456789abcdef","seq":%d,"part":0,"parts":1,`+
			`"start":1772618400000,"end":1772618405000,"url":"https://shop.de/"}`, seq)
		req := httptest.NewRequest(http.MethodPost, "/api/rec", strings.NewReader(meta+"\n"+data))
		req.RemoteAddr = addr + ":1"
		req.Header.Set("User-Agent", chromeUA)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}
	accepted := 0
	for seq := range 60 {
		if post(seq, "198.51.100.23") == http.StatusAccepted {
			accepted++
		}
	}
	if want := recBytesBurst / (len(data)); accepted != want {
		t.Errorf("one address: %d uploads of 60 KB accepted, want %d (the burst)", accepted, want)
	}
	if got := post(0, "198.51.100.24"); got != http.StatusAccepted {
		t.Errorf("another address: %d", got)
	}
}
