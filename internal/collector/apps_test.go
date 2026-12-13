package collector

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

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
		Sites: fakeSites{1: {ID: 1, OrgID: 9, Domain: "com.example.shop", Profile: sites.ProfileApp, Privacy: &priv},
			2: {ID: 2, OrgID: 9, Domain: "shop.de", Profile: sites.ProfileWebsite, Privacy: &priv}},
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
		"app":{"version":"2.4.1","build":"412","platform":"ios","os":"iOS","os_version":"18.1","device":"iPhone15,2","device_type":"mobile","sdk":"flutter/0.1.0","extra":"ignored"}},
	 {"site":1,"type":"app_install","url":"app://com.example.shop/","vid":"0123456789abcdef","ts":` + ms(2*time.Hour) + `},
	 {"site":1,"type":"exception","url":"app://com.example.shop/checkout","vid":"0123456789abcdef","name":"StateError‮",
		"props":{"message":"no user ann@example.com from 203.0.113.9 card 4111111111111111","fatal":"true","fingerprint":"forged"},
		"stack":"#0 pay (package:shop/pay.dart:42:7)\n#1 ​main (2001:db8::1)"},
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
	if a := pv.App; a == nil || a.Version != "2.4.1" || a.Platform != "ios" || a.Device != "iPhone15,2" || a.SDK != "flutter/0.1.0" {
		t.Errorf("app context %+v", pv.App)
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

func TestAppValidation(t *testing.T) {
	mux, pub, _ := appHarness(t, sites.ConsentOptional)
	for name, body := range map[string]string{
		"app url on a website":   `{"site":2,"type":"pageview","url":"app://com.example.shop/"}`,
		"other scheme":           `{"site":1,"type":"pageview","url":"ftp://com.example.shop/"}`,
		"bad platform":           `{"site":1,"type":"pageview","url":"app://com.example.shop/","app":{"platform":"symbian"}}`,
		"bad device type":        `{"site":1,"type":"pageview","url":"app://com.example.shop/","app":{"device_type":"car"}}`,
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
		"user a.b+c@mail.example.org failed": "user <email> failed",
		"connect 10.0.0.12:443 refused":      "connect <ip>:443 refused",
		"host fe80::1 and ::1 down":          "host <ip> and <ip> down",
		"order 1234567 / iban 12345678":      "order 1234567 / iban <num>",
		"main.dart:42:7 at 12:30:45":         "main.dart:42:7 at 12:30:45",
		"version 2.4.1":                      "version 2.4.1",
	} {
		if got := scrub(in); got != want {
			t.Errorf("scrub(%q) = %q, want %q", in, got, want)
		}
	}
	if got := stripInvisible("a‮b\x00c\nd\te​", true); got != "abc\nd\te" {
		t.Errorf("stripInvisible = %q", got)
	}
	if got := cutBytes("aé", 2); got != "a" {
		t.Errorf("cutBytes = %q", got)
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
