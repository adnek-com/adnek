package collector

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

// Credentials, ;-separated, array-style and hash-bang parameters are stripped too (L1).
func TestStripParamsGaps(t *testing.T) {
	var p sites.Privacy
	for in, want := range map[string]string{
		"https://user:SECRETPW@other.example/dl":     "https://other.example/dl",
		"https://user@a.de/?x=1#y":                   "https://a.de/?x=1#y",
		"https://a.de/p@q?x=@":                       "https://a.de/p@q?x=@", // @ outside the authority stays
		"https://a.de/?a=1;token=SECRET3":            "https://a.de/?a=1",
		"https://a.de/?a=1;b=2&token=S;c=3":          "https://a.de/?a=1;b=2;c=3",
		"https://a.de/?user[email]=x&user[name]=bob": "https://a.de/?user[name]=bob",
		"https://a.de/?user%5Bemail%5D=x&q=1":        "https://a.de/?q=1",
		"https://a.de/#!token=SECRET6&x=1":           "https://a.de/#x=1",
		"https://a.de/#!/route?code=1&tab=2":         "https://a.de/#!/route?tab=2",
		"https://a.de/?a=1&&b=2":                     "https://a.de/?a=1&b=2",
		// Credential-like names beyond the list, in query and fragment; campaign and common params stay.
		"https://a.de/?id_token=x&client_secret=y&X-Amz-Signature=z&PHPSESSID=s&stripe_key=k&page=2": "https://a.de/?page=2",
		"https://a.de/#access_token=x&state=1&jwt=y":                                                 "https://a.de/#state=1",
		"https://a.de/?utm_source=n&utm_campaign=c&gclid=g&fbclid=f&author=a&ref=r&q=x":              "https://a.de/?utm_source=n&utm_campaign=c&gclid=g&fbclid=f&author=a&ref=r&q=x",
	} {
		if got := stripParams(in, p); got != want {
			t.Errorf("stripParams(%q) = %q, want %q", in, got, want)
		}
	}
}

// Events whose page is not on the site's domain (or an allowed host) are dropped with 202 (M2a).
func TestForeignHostDropped(t *testing.T) {
	h := newHarness(t)
	for _, u := range []string{"https://attacker.example/x", "https://shop.de.attacker.example/"} {
		if rec := h.do(http.MethodPost, `{"site":1,"type":"pageview","url":"`+u+`"}`, nil); rec.Code != http.StatusAccepted {
			t.Fatalf("%s: status %d", u, rec.Code)
		}
	}
	if len(h.pub.evs) != 0 {
		t.Fatalf("published %d foreign-host events, want 0", len(h.pub.evs))
	}
	h.do(http.MethodPost, `{"site":1,"type":"pageview","url":"https://www.shop.de/"}`, nil)
	if len(h.pub.evs) != 1 {
		t.Fatal("subdomain of the site domain must be accepted")
	}
}

// A client address gets burst events, then 429 until the bucket refills; other addresses are unaffected (M2b).
func TestCollectorRateLimit(t *testing.T) {
	now := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	pub := &fakePub{}
	mux := http.NewServeMux()
	New(Options{
		Sites: fakeSites{1: {ID: 1, OrgID: 9}}, Salts: &fakeSalts{}, Publisher: pub,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return now },
		Rate: 2, Burst: 5,
	}).Routes(mux)
	post := func(remote string, n int) *httptest.ResponseRecorder {
		body := "[" + strings.Repeat(`{"site":1,"type":"pageview","url":"https://a.de/"},`, n)
		req := httptest.NewRequest(http.MethodPost, "/api/event", strings.NewReader(strings.TrimSuffix(body, ",")+"]"))
		req.RemoteAddr = remote
		req.Header.Set("User-Agent", chromeUA)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	if rec := post("198.51.100.1:1", 5); rec.Code != http.StatusAccepted {
		t.Fatalf("burst: %d", rec.Code)
	}
	if rec := post("198.51.100.1:2", 1); rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("over burst: %d %v", rec.Code, rec.Header())
	}
	if rec := post("198.51.100.2:1", 1); rec.Code != http.StatusAccepted {
		t.Fatalf("other address: %d", rec.Code)
	}
	if rec := post("[2001:db8::1]:1", 5); rec.Code != http.StatusAccepted {
		t.Fatalf("v6 burst: %d", rec.Code)
	}
	if rec := post("[2001:db8::ffff]:1", 1); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("same IPv6 /64: %d, want 429", rec.Code)
	}
	now = now.Add(time.Second) // 2 tokens refilled
	if rec := post("198.51.100.1:3", 2); rec.Code != http.StatusAccepted {
		t.Fatalf("after refill: %d", rec.Code)
	}
	if len(pub.evs) != 13 {
		t.Errorf("published %d, want 13", len(pub.evs))
	}
	l := newRateLimiter("collector", 2, 5)
	l.take(clientKey(netip.MustParseAddr("192.0.2.1")), 1, now)
	l.take(clientKey(netip.MustParseAddr("192.0.2.2")), 1, now.Add(time.Minute)) // sweep drops the refilled bucket
	if len(l.buckets) != 1 {
		t.Errorf("%d buckets after sweep, want 1", len(l.buckets))
	}
	if newRateLimiter("collector", 0, 5) != nil {
		t.Error("rate 0 must disable the limit")
	}
}

// Content tracking props carry URLs: they are stripped like page URLs, the caller's map stays untouched.
func TestStripProps(t *testing.T) {
	in := map[string]string{"content_target": "https://shop.example/sale?token=abc&x=1", "content_piece": "/img.jpg#sig=1&jwt=2",
		"content_name": "Hero?token=kept"}
	got := stripProps(in, sites.Privacy{})
	if got["content_target"] != "https://shop.example/sale?x=1" || got["content_piece"] != "/img.jpg#sig=1" ||
		got["content_name"] != "Hero?token=kept" || in["content_target"] != "https://shop.example/sale?token=abc&x=1" {
		t.Errorf("stripProps = %v (input %v)", got, in)
	}
}
