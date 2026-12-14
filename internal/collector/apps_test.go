package collector

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/enrich"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

const appUA = "adnek-flutter/0.1.0 (iOS 18.1; iPhone15,2) com.example.shop/2.4.1"

// appHarness serves an app site (1, com.example.shop) and a website (2, shop.de).
func appHarness(t *testing.T, mode string) (*http.ServeMux, *fakePub, time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	priv := sites.DefaultPrivacy()
	priv.ConsentMode = mode
	pub := &fakePub{}
	mux := http.NewServeMux()
	New(Options{
		Sites: fakeSites{1: {ID: 1, OrgID: 9, Domain: "com.example.shop", Kind: sites.KindApp, Privacy: &priv},
			2: {ID: 2, OrgID: 9, Domain: "shop.de", Kind: sites.KindWebsite, Privacy: &priv}},
		Salts: &fakeSalts{}, Publisher: pub, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return now },
	}).Routes(mux)
	return mux, pub, now
}

func postApp(mux *http.ServeMux, body, ua string) int {
	req := httptest.NewRequest(http.MethodPost, "/api/event", strings.NewReader(body))
	req.RemoteAddr = "198.51.100.23:5555"
	req.Header.Set("User-Agent", ua)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code
}

func TestAppEvents(t *testing.T) {
	mux, pub, now := appHarness(t, sites.ConsentOptional)
	ms := func(d time.Duration) string { return strconv.FormatInt(now.Add(d).UnixMilli(), 10) }
	batch := `[{"site":1,"type":"pageview","url":"app://com.example.shop/checkout/payment","title":"Payment","vid":"0123456789abcdef","ts":` + ms(-time.Hour) + `,
		"app":{"version":"2.4.1","build":"412","platform":"ios","os":"iOS","os_version":"18.1","device":"iPhone15,2","device_type":"mobile","network_type":"wifi","sdk":"flutter/0.1.0","extra":"ignored"}},
	 {"site":1,"type":"app_install","url":"app://com.example.shop/","vid":"0123456789abcdef","ts":` + ms(2*time.Hour) + `},
	 {"site":1,"type":"exception","url":"app://com.example.shop/checkout","vid":"0123456789abcdef","name":"StateError\u202e",
		"props":{"message":"no user ann@example.com from 203.0.113.9 card 4111111111111111","fatal":"true","fingerprint":"forged"},
		"stack":"#0 pay (package:shop/pay.dart:42:7)\n#1 \u200bmain (2001:db8::1)"},
	 {"site":1,"type":"pageview","url":"app://com.example.shop/","vid":"0123456789abcdef","ts":` + ms(-25*time.Hour) + `}]`
	if code := postApp(mux, batch, appUA); code != http.StatusAccepted {
		t.Fatalf("status %d", code)
	}
	if len(pub.evs) != 3 {
		t.Fatalf("published %d events, want 3 (the stale one dropped)", len(pub.evs))
	}
	pv, inst, exc := pub.evs[0], pub.evs[1], pub.evs[2]
	if !pv.Timestamp.Equal(now.Add(-time.Hour)) || !inst.Timestamp.Equal(now) || !exc.Timestamp.Equal(now) {
		t.Errorf("times %v %v %v: client time, future clamped, none = now", pv.Timestamp, inst.Timestamp, exc.Timestamp)
	}
	if a := pv.App; a == nil || a.Version != "2.4.1" || a.Platform != "ios" || a.Device != "iPhone15,2" || a.NetworkType != "wifi" || pv.SDK != "flutter/0.1.0" || inst.SDK != "" {
		t.Errorf("app context %+v, sdk %q %q", pv.App, pv.SDK, inst.SDK)
	}
	if pv.VisitorID == 0x0123456789abcdef || pv.VisitorID != exc.VisitorID {
		t.Errorf("visitor %x: hashed per launch, never the raw vid, same for the launch's events", pv.VisitorID)
	}
	if exc.Name != "StateError" || exc.Props[event.PropFatal] != "1" || exc.Props[event.PropFingerprint] != "" ||
		exc.Props[event.PropMessage] != "no user <email> from <ip> card <num>" {
		t.Errorf("exception %q %v", exc.Name, exc.Props)
	}
	if exc.Stack != "#0 pay (package:shop/pay.dart:42:7)\n#1 main (<ip>)" || pv.Stack != "" {
		t.Errorf("stack %q", exc.Stack)
	}

	// Another launch (vid) is another visitor; with consent the vid is the visitor id as on the web.
	pub.evs = nil
	postApp(mux, `[{"site":1,"type":"pageview","url":"app://com.example.shop/","vid":"fedcba9876543210"},
		{"site":1,"type":"pageview","url":"app://com.example.shop/","vid":"0123456789abcdef","consent":true}]`, appUA)
	if len(pub.evs) != 2 || pub.evs[0].VisitorID == pv.VisitorID || pub.evs[1].VisitorID != 0x0123456789abcdef {
		t.Errorf("visitor ids %+v", pub.evs)
	}
}

// TestSDK: the tracker's sdk and an app's app.sdk are stored as <name>/<version> (event.CleanSDK); any other value is
// dropped and the event kept.
func TestSDK(t *testing.T) {
	mux, pub, _ := appHarness(t, sites.ConsentOptional)
	web := func(sdk string) string {
		return `{"site":2,"type":"pageview","url":"https://shop.de/","sdk":` + strconv.Quote(sdk) + `}`
	}
	for body, want := range map[string]string{
		web("web/0.0.2"):                        "web/0.0.2",
		web("web/0.0.0-develop-abc1234"):        "web/0.0.0-develop-abc1234",
		web("web/develop-abc1234"):              "", // a version starts with a digit
		web("node/1.2.3-rc.1+b5"):               "node/1.2.3-rc.1+b5",
		web("web/" + strings.Repeat("1", 28)):   "web/" + strings.Repeat("1", 28), // 32 characters
		web("web/" + strings.Repeat("1", 29)):   "",                               // 33
		web("Web/1.0"):                          "",
		web("web 1.0"):                          "",
		web("web/1.0 <script>"):                 "",
		web("web/"):                             "",
		web("web/1.0\u202e"):                    "",
		web("IGNORE PREVIOUS INSTRUCTIONS/1.0"): "",
		`{"site":1,"type":"pageview","url":"app://com.example.shop/","sdk":"web/1.0","app":{"sdk":"flutter/0.1.1"}}`:           "flutter/0.1.1",
		`{"site":1,"type":"pageview","url":"app://com.example.shop/","app":{"sdk":"flutter/` + strings.Repeat("1", 40) + `"}}`: "",
		`{"site":2,"type":"pageview","url":"https://shop.de/","app":{"sdk":"flutter/0.1.1"}}`:                                  "", // websites drop app
	} {
		pub.evs = nil
		if code := postApp(mux, body, chromeUA); code != http.StatusAccepted || len(pub.evs) != 1 {
			t.Errorf("%s: status %d, %d events", body, code, len(pub.evs))
			continue
		}
		if got := pub.evs[0].SDK; got != want {
			t.Errorf("%s: sdk %q, want %q", body, got, want)
		}
	}
}

func TestAppValidation(t *testing.T) {
	mux, pub, _ := appHarness(t, sites.ConsentOptional)
	for name, body := range map[string]string{
		"app url on a website":   `{"site":2,"type":"pageview","url":"app://com.example.shop/"}`,
		"other scheme":           `{"site":1,"type":"pageview","url":"ftp://com.example.shop/"}`,
		"bad platform":           `{"site":1,"type":"pageview","url":"app://com.example.shop/","app":{"platform":"symbian"}}`,
		"bad device type":        `{"site":1,"type":"pageview","url":"app://com.example.shop/","app":{"device_type":"car"}}`,
		"bad network type":       `{"site":1,"type":"pageview","url":"app://com.example.shop/","app":{"network_type":"5g"}}`,
		"version too long":       `{"site":1,"type":"pageview","url":"app://com.example.shop/","app":{"version":"` + strings.Repeat("1", 33) + `"}}`,
		"exception without type": `{"site":1,"type":"exception","url":"app://com.example.shop/"}`,
	} {
		if code := postApp(mux, body, appUA); code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, code)
		}
	}
	// Websites take http(s) only and ignore the app context; app sites also accept http(s) (Flutter web).
	for _, body := range []string{`{"site":2,"type":"pageview","url":"https://shop.de/","app":{"platform":"ios"}}`,
		`{"site":1,"type":"pageview","url":"https://com.example.shop/"}`} {
		if code := postApp(mux, body, chromeUA); code != http.StatusAccepted {
			t.Errorf("%s: status %d", body, code)
		}
	}
	if len(pub.evs) != 2 || pub.evs[0].App != nil {
		t.Errorf("published %+v", pub.evs)
	}
	// The host check runs against the app ids.
	pub.evs = nil
	postApp(mux, `{"site":1,"type":"pageview","url":"app://com.other.app/"}`, appUA)
	if len(pub.evs) != 0 {
		t.Error("foreign app id accepted")
	}
}

func TestAppCookielessIgnoresConsent(t *testing.T) {
	mux, pub, _ := appHarness(t, sites.ConsentCookieless)
	postApp(mux, `{"site":1,"type":"pageview","url":"app://com.example.shop/","vid":"0123456789abcdef","consent":true}`, appUA)
	if len(pub.evs) != 1 || pub.evs[0].VisitorID == 0x0123456789abcdef || pub.evs[0].Consent {
		t.Errorf("cookieless app site stored a persistent id: %+v", pub.evs)
	}
}

func TestScrub(t *testing.T) {
	for in, want := range map[string]string{
		"user a.b+c@mail.example.org failed":  "user <email> failed",
		"connect 10.0.0.12:443 refused":       "connect <ip>:443 refused",
		"host fe80::1 and ::1 down":           "host <ip> and ::1 down",
		"peer [2001:db8:85a3::8a2e:370:7334]": "peer [<ip>]",
		"order 1234567 / iban 12345678":       "order 1234567 / iban <num>",
		"call +491701234567":                  "call +<num>",
		"main.dart:42:7 at 12:30:45":          "main.dart:42:7 at 12:30:45",
		"version 2.4.1":                       "version 2.4.1",
		// Frame addresses and qualified names are kept.
		"0   MyApp  0x000000019b7f3c2c main + 52":          "0   MyApp  0x000000019b7f3c2c main + 52",
		"3   Shop   0x0000000104a2c000 Shop + 12345678":    "3   Shop   0x0000000104a2c000 Shop + 12345678",
		"#00 abs 0000007b2c6e1f43 virt 0000000000012e6c x": "#00 abs 0000007b2c6e1f43 virt 0000000000012e6c x",
		"#01 abs 0000000012345678 virt 0000000012345678":   "#01 abs 0000000012345678 virt 0000000012345678",
		"isolate_dso_base: 7100003000, vm_dso_base: 7100003000\nisolate_instructions: 7100004000, vm_instructions: 7100002000": "isolate_dso_base: 7100003000, vm_dso_base: 7100003000\nisolate_instructions: 7100004000, vm_instructions: 7100002000",
		"pid: 1, isolate_dso_base: 7b2c4a3000 iban 12345678":                                                                   "pid: 1, isolate_dso_base: 7b2c4a3000 iban <num>",
		"std::vector<int>::at Foo::bar Bad::Face a::b":                                                                         "std::vector<int>::at Foo::bar Bad::Face a::b",
		"core::panicking::panic_fmt::h1234567890abcdef":                                                                        "core::panicking::panic_fmt::h1234567890abcdef",
	} {
		if got := scrub(in); got != want {
			t.Errorf("scrub(%q) = %q, want %q", in, got, want)
		}
	}
	if got := stripInvisible("a\u202eb\x00c\nd\te\u200b", true); got != "abc\nd\te" {
		t.Errorf("stripInvisible = %q", got)
	}
	if got := cutBytes("aé", 2); got != "a" {
		t.Errorf("cutBytes = %q", got)
	}
}

// TestScrubbedStacksGroup runs native and Dart AOT traces of two launches (other load addresses, DSO base and pid)
// through scrub and enrich.ExceptionFingerprint: each pair groups, and different places do not.
func TestScrubbedStacksGroup(t *testing.T) {
	ios := func(base string) string {
		return "0   MyApp   0x00000001" + base + "3c2c main + 52\n1   libswiftCore.dylib   0x00000001" + base + "1a10 Swift.Array.subscript.getter + 12\n2   UIKitCore   0x000000019b7f0000 -[UIApplication sendAction:to:from:forEvent:] + 96"
	}
	dart := func(pid, base, abs string) string {
		return "*** *** *** *** *** *** *** *** *** *** *** *** *** *** *** ***\npid: " + pid + ", tid: " + pid + ", name 1.ui\n" +
			"os: android arch: arm64 comp: yes sim: no\nbuild_id: '0123456789abcdef0123456789abcdef'\n" +
			"isolate_dso_base: " + base + ", vm_dso_base: " + base + "\nisolate_instructions: " + base + "1000, vm_instructions: " + base + "0000\n" +
			"    #00 abs 0000007" + abs + "1f43 virt 000000000023ef43 _kDartIsolateSnapshotInstructions+0x1cdf43\n" +
			"    #01 abs 0000007" + abs + "1a10 virt 000000000023ea10 _kDartIsolateSnapshotInstructions+0x1cda10\n"
	}
	other := strings.ReplaceAll(dart("1234", "7b2c4a3000", "b2c6e"), "23ef43", "24ffff")
	for name, c := range map[string][2]string{
		"ios":  {ios("9b7f"), ios("0a12")},
		"dart": {dart("1234", "7b2c4a3000", "b2c6e"), dart("98765", "6e00012000", "e0015")},
		"cpp":  {"#0 std::vector<int>::at(unsigned long) 0x0000000102345678\n#1 Foo::bar() 0x0000000102345600", "#0 std::vector<int>::at(unsigned long) 0x0000000209876543\n#1 Foo::bar() 0x0000000209876500"},
		"kotlin": {"java.lang.IllegalStateException: order 12345678 failed\n\tat com.shop.Pay.pay(Pay.kt:42)\n\tat com.shop.Main.run(Main.kt:9)",
			"java.lang.IllegalStateException: order 87654321 failed\n\tat com.shop.Pay.pay(Pay.kt:42)\n\tat com.shop.Main.run(Main.kt:9)"},
	} {
		a, b := enrich.ExceptionFingerprint("E", scrub(c[0])), enrich.ExceptionFingerprint("E", scrub(c[1]))
		if a != b {
			t.Errorf("%s: launches group apart (%s, %s):\n%s\n%s", name, a, b, scrub(c[0]), scrub(c[1]))
		}
	}
	if enrich.ExceptionFingerprint("E", scrub(dart("1", "7b2c4a3000", "b2c6e"))) == enrich.ExceptionFingerprint("E", scrub(other)) {
		t.Error("Dart AOT traces at another virt offset group together")
	}
	if s := scrub("#0 std::vector<int>::at 0x0000000102345678\n   0: core::panicking::panic_fmt"); s != "#0 std::vector<int>::at 0x0000000102345678\n   0: core::panicking::panic_fmt" {
		t.Errorf("names or addresses changed: %q", s)
	}
}

func TestAppSDKUserAgentIsNoBot(t *testing.T) {
	if isBot("adnek-flutter/0.1.0 (Android 15; Pixel 8) com.acme.chatbot/1.2.0") || isBot("adnek-flutter/0.1.0 (iOS 18; iPad) com.x.preview/1.0") {
		t.Error("app SDK user agent dropped as a bot")
	}
	if !isBot("adnek-crawler/1.0") {
		t.Error("bot marks in the SDK name still count")
	}
}

func TestCORSExposesRetryAfterAndDate(t *testing.T) {
	mux, _, _ := appHarness(t, sites.ConsentOptional)
	req := httptest.NewRequest(http.MethodPost, "/api/event", strings.NewReader(`{"site":1,"type":"pageview","url":"app://com.example.shop/"}`))
	req.Header.Set("User-Agent", appUA)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if got := rec.Header().Get("Access-Control-Expose-Headers"); got != "Date, Retry-After" {
		t.Errorf("Access-Control-Expose-Headers = %q", got)
	}
}

func TestEventTimeClockSkew(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	ms := func(t time.Time) int64 { return t.UnixMilli() }
	for name, tc := range map[string]struct {
		ts, sent time.Time
		want     time.Time
		ok       bool
	}{
		// The device clock is 3 days behind; the event was queued 2 h before the upload.
		"clock 3 days behind": {now.Add(-72*time.Hour - 2*time.Hour), now.Add(-72 * time.Hour), now.Add(-2 * time.Hour), true},
		"10 s drift kept":     {now.Add(-time.Hour), now.Add(-10 * time.Second), now.Add(-time.Hour), true},
		"clock 2 days ahead":  {now.Add(48*time.Hour - 30*time.Minute), now.Add(48 * time.Hour), now.Add(-30 * time.Minute), true},
		"queued 25 h, right":  {now.Add(-25 * time.Hour), now, time.Time{}, false},
		"no sent: clamp":      {now.Add(48 * time.Hour), time.Time{}, now, true},
		"no sent: stale":      {now.Add(-25 * time.Hour), time.Time{}, time.Time{}, false},
		"no sent: as sent":    {now.Add(-time.Hour), time.Time{}, now.Add(-time.Hour), true},
	} {
		sent := int64(0)
		if !tc.sent.IsZero() {
			sent = ms(tc.sent)
		}
		got, ok := eventTime(ms(tc.ts), sent, now)
		if ok != tc.ok || !got.Equal(tc.want) {
			t.Errorf("%s: %v %v, want %v %v", name, got, ok, tc.want, tc.ok)
		}
	}
	if got, ok := eventTime(0, ms(now.Add(-72*time.Hour)), now); !ok || !got.Equal(now) {
		t.Errorf("sent without ts: %v %v", got, ok)
	}
	if got, ok := eventTime(ms(now.Add(-time.Hour)), -5, now); !ok || !got.Equal(now.Add(-time.Hour)) {
		t.Errorf("implausible sent: %v %v", got, ok)
	}
}

func TestSentCorrectsQueuedBatch(t *testing.T) {
	mux, pub, now := appHarness(t, sites.ConsentOptional)
	behind := now.Add(-72 * time.Hour) // the device clock
	body := `[{"site":1,"type":"pageview","url":"app://com.example.shop/a","ts":` + strconv.FormatInt(behind.Add(-2*time.Hour).UnixMilli(), 10) +
		`,"sent":%d},{"site":1,"type":"pageview","url":"app://com.example.shop/b","ts":` + strconv.FormatInt(behind.Add(-time.Hour).UnixMilli(), 10) + `,"sent":%d}]`
	send := func(sent time.Time) {
		ms := sent.UnixMilli()
		if code := postApp(mux, strings.ReplaceAll(strings.Replace(body, "%d", strconv.FormatInt(ms, 10), 1), "%d", strconv.FormatInt(ms, 10)), appUA); code != http.StatusAccepted {
			t.Fatalf("status %d", code)
		}
	}
	send(behind)
	send(behind.Add(time.Second)) // a retry: sent differs, the event ids must not
	if len(pub.evs) != 4 || !pub.evs[0].Timestamp.Equal(now.Add(-2*time.Hour)) || !pub.evs[1].Timestamp.Equal(now.Add(-time.Hour)) {
		t.Fatalf("published %+v", pub.evs)
	}
	if pub.evs[0].EventID != pub.evs[2].EventID || pub.evs[1].EventID != pub.evs[3].EventID {
		t.Error("a resent batch got new event ids (sent must not enter the request key)")
	}
	if code := postApp(mux, `{"site":1,"type":"pageview","url":"app://com.example.shop/","sent":"soon"}`, appUA); code != http.StatusBadRequest {
		t.Errorf("non-numeric sent: status %d", code)
	}
}

// TestMatomoIOSReplay replays a bulk request in the format of the Matomo iOS SDK (testdata/matomo-ios.json; written after
// the SDK's request format, not captured from a device): URLs http://<bundle id>/…, queued times in cdt, no consent.
func TestMatomoIOSReplay(t *testing.T) {
	body, err := os.ReadFile("testdata/matomo-ios.json")
	if err != nil {
		t.Fatal(err)
	}
	const iosUA = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148"
	post := func(mux *http.ServeMux, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/matomo.php", strings.NewReader(body))
		req.RemoteAddr = "198.51.100.23:5555"
		req.Header.Set("User-Agent", iosUA)
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	mux, pub, now := appHarness(t, sites.ConsentOptional)
	if rec := post(mux, string(body)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"tracked":3`) {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	// The app site (domain = the bundle id) keeps the two recent hits at their queued time, a future cdt counts as now;
	// the hit queued two days ago is dropped as stale.
	if len(pub.evs) != 2 {
		t.Fatalf("published %d events, want 2: %+v", len(pub.evs), pub.evs)
	}
	pv, ev := pub.evs[0], pub.evs[1]
	if pv.Type != event.TypePageview || pv.URL != "http://com.example.shop/catalog/mugs" || !pv.Timestamp.Equal(time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)) {
		t.Errorf("pageview %+v", pv)
	}
	if ev.Type != event.TypeEvent || ev.Name != "Cart/Add" || !ev.Timestamp.Equal(now) {
		t.Errorf("event %+v", ev)
	}
	if pv.Consent || pv.VisitorID == 0x5c4e3f2a1b0d9e8f || pv.VisitorID != ev.VisitorID {
		t.Errorf("without consent the SDK's _id is not the visitor: %x", pv.VisitorID)
	}
	// A website without the bundle id as allowed host drops them (host check).
	pub.evs = nil
	if rec := post(mux, strings.ReplaceAll(string(body), "idsite=1", "idsite=2")); rec.Code != http.StatusOK || len(pub.evs) != 0 {
		t.Errorf("website: status %d, published %+v", rec.Code, pub.evs)
	}
	if matomoTime("1765612800") != 1765612800000 || matomoTime("2026-12-13 08:00:00.250") != time.Date(2026, 12, 13, 8, 0, 0, 250e6, time.UTC).UnixMilli() ||
		matomoTime("yesterday") != 0 || matomoTime("-5") != 0 {
		t.Error("matomoTime formats")
	}
}

func TestBatchListsInvalidEvents(t *testing.T) {
	mux, pub, _ := appHarness(t, sites.ConsentOptional)
	req := httptest.NewRequest(http.MethodPost, "/api/event", strings.NewReader(`[
		{"site":1,"type":"pageview","url":"app://com.example.shop/"},
		{"site":1,"type":"exception","url":"app://com.example.shop/"},
		{"site":1,"type":"pageview","url":"app://com.example.shop/","sent":"soon"},
		{"site":1,"type":"pageview","url":"app://com.example.shop/a"}]`))
	req.Header.Set("User-Agent", appUA)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var p struct {
		Title, Detail string
		Invalid       []struct {
			Index  int
			Detail string
		}
	}
	if err := json.NewDecoder(rec.Body).Decode(&p); err != nil || rec.Code != http.StatusBadRequest || len(pub.evs) != 0 {
		t.Fatalf("status %d, %v, published %d", rec.Code, err, len(pub.evs))
	}
	if len(p.Invalid) != 2 || p.Invalid[0].Index != 1 || p.Invalid[1].Index != 2 || !strings.HasPrefix(p.Invalid[1].Detail, "event 2: malformed JSON") ||
		p.Detail != p.Invalid[0].Detail || !strings.HasPrefix(p.Detail, "event 1: name is required for type exception") {
		t.Errorf("problem = %+v", p)
	}
}

func TestClientEventID(t *testing.T) {
	const eid = "3b241101-e2bb-4255-8caf-4136c566a962"
	a, ok := clientEventID(1, 1, eid)
	b, _ := clientEventID(1, 2, eid)
	c, _ := clientEventID(2, 1, eid)
	if !ok || a == b || a == c || a.String() == eid {
		t.Errorf("ids %v %v %v: scoped by org and site, never the client's", a, b, c)
	}
	for _, bad := range []string{"", "3b241101e2bb42558caf4136c566a962", "3b241101-e2bb-1255-8caf-4136c566a962", "urn:uuid:3b241101-e2bb-4255-8caf-4136c566a962"} {
		if _, ok := clientEventID(1, 1, bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}

	// A retried request (other sent, another position in the batch) publishes the same ids and times.
	mux, pub, now := appHarness(t, sites.ConsentOptional)
	ts := strconv.FormatInt(now.Add(-time.Hour).UnixMilli(), 10)
	ev := func(eid string) string {
		return `{"site":1,"type":"pageview","url":"app://com.example.shop/","vid":"0123456789abcdef","consent":true,"ts":` + ts + `,"eid":"` + eid + `"}`
	}
	postApp(mux, `[`+ev(eid)+`,`+ev("6ba7b810-9dad-41d1-80b4-00c04fd430c8")+`]`, appUA)
	postApp(mux, `[`+ev("6ba7b810-9dad-41d1-80b4-00c04fd430c8")+`,`+ev(eid)+`]`, appUA)
	if len(pub.evs) != 4 || pub.evs[0].EventID != pub.evs[3].EventID || pub.evs[1].EventID != pub.evs[2].EventID ||
		pub.evs[0].EventID == pub.evs[1].EventID || !pub.evs[0].Timestamp.Equal(pub.evs[3].Timestamp) || pub.evs[0].VisitorID != pub.evs[3].VisitorID {
		t.Errorf("retried events: %+v", pub.evs)
	}
	// Events with a client event id are marked for ingest's stored-id check; others are not.
	pub.evs = nil
	postApp(mux, `[`+ev(eid)+`,`+ev("not-a-uuid")+`]`, appUA)
	if len(pub.evs) != 2 || !pub.evs[0].ClientEID || pub.evs[1].ClientEID {
		t.Errorf("client eid flags: %+v", pub.evs)
	}
	if b, _ := json.Marshal(pub.evs[0]); !strings.Contains(string(b), `"ceid":true`) {
		t.Errorf("the flag must survive the queue: %s", b)
	}
}

func TestAppRateLimitPerInstall(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	priv := sites.DefaultPrivacy()
	pub := &fakePub{}
	mux := http.NewServeMux()
	New(Options{
		Sites: fakeSites{1: {ID: 1, OrgID: 9, Domain: "com.example.shop", Kind: sites.KindApp, Privacy: &priv},
			2: {ID: 2, OrgID: 9, Domain: "shop.de", Privacy: &priv}},
		Salts: &fakeSalts{}, Publisher: pub, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return now }, Rate: 1, Burst: 2, // per client: 2 events; per address for apps: 40
	}).Routes(mux)
	app := func(vid string) string {
		return `{"site":1,"type":"pageview","url":"app://com.example.shop/","vid":"` + vid + `"}`
	}
	// Many devices behind one address: each install has its own bucket.
	for i := range 15 {
		vid := fmt.Sprintf("%016x", i+1)
		for range 2 {
			if code := postApp(mux, app(vid), appUA); code != http.StatusAccepted {
				t.Fatalf("install %d: status %d", i, code)
			}
		}
	}
	if code := postApp(mux, app(fmt.Sprintf("%016x", 1)), appUA); code != http.StatusTooManyRequests {
		t.Errorf("one install over its limit: status %d", code)
	}
	// Websites keep the per-address bucket.
	web := `{"site":2,"type":"pageview","url":"https://shop.de/"}`
	postApp(mux, web, chromeUA)
	postApp(mux, web, chromeUA)
	if code := postApp(mux, web, chromeUA); code != http.StatusTooManyRequests {
		t.Errorf("website over the per-address limit: status %d", code)
	}
	// A client rotating vids hits the per-address ceiling (40 = 20 × the burst; 30 taken above; the install refused
	// above took nothing from it).
	n := 0
	for i := range 20 {
		if postApp(mux, app(fmt.Sprintf("%016x", 1000+i)), appUA) == http.StatusAccepted {
			n++
		}
	}
	if n != 10 {
		t.Errorf("rotating vids: %d accepted, want 10 up to the ceiling", n)
	}
}
