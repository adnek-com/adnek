package collector

import (
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/privacy"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestTrackingExtensions(t *testing.T) {
	h := newHarness(t)
	h.mux = http.NewServeMux()
	priv := sites.DefaultPrivacy()
	priv.CrossDomain, priv.UserIDEnabled = true, true
	key := []byte("0123456789abcdef0123456789abcdef")
	New(Options{
		Sites: fakeSites{5: {ID: 5, OrgID: 9, Domain: "shop.de", Privacy: &priv, SearchParams: "q,query"},
			6: {ID: 6, OrgID: 9, Domain: "shop.de", SearchParams: strings.Join(sites.DefaultSearchParams, ",")}},
		Salts: h.salts, Publisher: h.pub, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return h.now }, UserIDKey: key,
	}).Routes(h.mux)
	xd := "00000000000000ab." + strconv.FormatInt(h.now.Add(-time.Minute).Unix(), 36)
	stale := "00000000000000ab." + strconv.FormatInt(h.now.Add(-time.Hour).Unix(), 36)

	for _, tc := range []struct {
		name, body string
		check      func(t *testing.T)
	}{
		{"search param on a pageview", `{"site":5,"type":"pageview","url":"https://shop.de/find?Q=red+shoes&x=1"}`, func(t *testing.T) {
			if ev := h.last(); ev.Props["search"] != "red shoes" {
				t.Errorf("props = %v", ev.Props)
			}
		}},
		{"explicit search", `{"site":5,"type":"search","url":"https://shop.de/","props":{"search":"mug","search_count":"0"}}`, func(t *testing.T) {
			if ev := h.last(); ev.Type != "search" || ev.Props["search_count"] != "0" || ev.Name != "" {
				t.Errorf("event = %+v", ev)
			}
		}},
		{"engagement with vitals", `{"site":5,"type":"page_engagement","url":"https://shop.de/","engaged":12345.6,"props":{"lcp":"2100","cls":"0.05"}}`, func(t *testing.T) {
			if ev := h.last(); ev.DurationMS != 12345 || ev.Props["cls"] != "0.05" {
				t.Errorf("event = %+v", ev)
			}
		}},
		{"scroll depth rounded", `{"site":5,"type":"page_engagement","url":"https://shop.de/","engaged":1000,"props":{"scroll":"74.6","lcp":"900"}}`, func(t *testing.T) {
			if ev := h.last(); ev.Props["scroll"] != "75" || ev.Props["lcp"] != "900" {
				t.Errorf("props = %v", ev.Props)
			}
		}},
		{"broken scroll depth dropped, report kept", `{"site":5,"type":"page_engagement","url":"https://shop.de/","engaged":1000,"props":{"scroll":"Infinity"}}`, func(t *testing.T) {
			if ev := h.last(); ev.DurationMS != 1000 || len(ev.Props) != 0 {
				t.Errorf("event = %+v", ev)
			}
		}},
		{"heartbeat keeps its page id", `{"site":5,"type":"page_engagement","url":"https://shop.de/","name":"mxitbdt1","engaged":15000}`, func(t *testing.T) {
			if ev := h.last(); ev.Name != "mxitbdt1" || ev.DurationMS != 15000 {
				t.Errorf("event = %+v", ev)
			}
		}},
		{"oversized page id dropped", `{"site":5,"type":"page_engagement","url":"https://shop.de/","name":"` + strings.Repeat("x", 17) + `"}`, func(t *testing.T) {
			if ev := h.last(); ev.Name != "" {
				t.Errorf("name = %q", ev.Name)
			}
		}},
		{"client hints reach the queue", `{"site":5,"type":"pageview","url":"https://shop.de/","uadata":{"platform":"Windows","platformVersion":"15.0.0"}}`, func(t *testing.T) {
			if ev := h.last(); ev.Hints == nil || ev.Hints.PlatformVersion != "15.0.0" {
				t.Errorf("hints = %+v", ev.Hints)
			}
		}},
		{"user id with consent", `{"site":5,"type":"pageview","url":"https://shop.de/","consent":true,"vid":"0123456789abcdef","uid":"alice"}`, func(t *testing.T) {
			if ev := h.last(); ev.UserID != privacy.UserIDHash(key, 5, "alice") {
				t.Errorf("user id = %q", ev.UserID)
			}
		}},
		{"user id without consent", `{"site":5,"type":"pageview","url":"https://shop.de/","uid":"alice"}`, func(t *testing.T) {
			if ev := h.last(); ev.UserID != "" {
				t.Errorf("user id = %q, want none without consent", ev.UserID)
			}
		}},
		{"user id on a site that keeps none", `{"site":6,"type":"pageview","url":"https://shop.de/","consent":true,"vid":"0123456789abcdef","uid":"alice"}`, func(t *testing.T) {
			if ev := h.last(); ev.UserID != "" {
				t.Errorf("user id = %q", ev.UserID)
			}
		}},
		{"fresh cross-domain id", `{"site":5,"type":"pageview","url":"https://shop.de/?adnek_xd=` + xd + `","consent":true,"vid":"0123456789abcdef"}`, func(t *testing.T) {
			if ev := h.last(); ev.VisitorID != 0xab || ev.URL != "https://shop.de/" {
				t.Errorf("vid %x url %s", ev.VisitorID, ev.URL)
			}
		}},
		{"stale cross-domain id", `{"site":5,"type":"pageview","url":"https://shop.de/?adnek_xd=` + stale + `","consent":true,"vid":"0123456789abcdef"}`, func(t *testing.T) {
			if ev := h.last(); ev.VisitorID != 0x0123456789abcdef || ev.URL != "https://shop.de/" {
				t.Errorf("vid %x url %s", ev.VisitorID, ev.URL)
			}
		}},
		{"content impression", `{"site":5,"type":"content_impression","url":"https://shop.de/","props":{"content_name":"Hero","content_piece":"sale.jpg"}}`, func(t *testing.T) {
			if ev := h.last(); ev.Type != "content_impression" || ev.Props["content_piece"] != "sale.jpg" {
				t.Errorf("event = %+v", ev)
			}
		}},
		{"form submit, malformed field dropped", `{"site":5,"type":"form","name":"signup","url":"https://shop.de/","value":12.5,"props":{"action":"submit","f.email":"1200,300,2,1,0,0","f.bad":"x"}}`, func(t *testing.T) {
			if ev := h.last(); ev.Name != "signup" || ev.Value != 12.5 || ev.Props["f.email"] != "1200,300,2,1,0,0" || len(ev.Props) != 2 {
				t.Errorf("event = %+v", ev)
			}
		}},
		{"media keeps its name, stripped like a URL", `{"site":5,"type":"media","name":"https://cdn.shop.de/a.mp4?token=x","url":"https://shop.de/","value":30,"props":{"action":"progress","progress":"25"}}`, func(t *testing.T) {
			if ev := h.last(); ev.Name != "https://cdn.shop.de/a.mp4" || ev.Value != 30 {
				t.Errorf("event = %+v", ev)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rec := h.do(http.MethodPost, tc.body, nil); rec.Code != http.StatusAccepted {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			tc.check(t)
		})
	}

	for name, body := range map[string]string{
		"search without keyword": `{"site":5,"type":"search","url":"https://shop.de/"}`,
		"content without name":   `{"site":5,"type":"content_interaction","url":"https://shop.de/"}`,
		"engaged too long":       `{"site":5,"type":"page_engagement","url":"https://shop.de/","engaged":3600000}`,
		"engagement other prop":  `{"site":5,"type":"page_engagement","url":"https://shop.de/","props":{"plan":"pro"}}`,
		"vital out of range":     `{"site":5,"type":"page_engagement","url":"https://shop.de/","props":{"lcp":"-1"}}`,
		"form without action":    `{"site":5,"type":"form","name":"f","url":"https://shop.de/","props":{"action":"type"}}`,
		"form without name":      `{"site":5,"type":"form","url":"https://shop.de/","props":{"action":"view"}}`,
		"media bad progress":     `{"site":5,"type":"media","name":"m","url":"https://shop.de/","props":{"action":"progress","progress":"30"}}`,
		"media watched too long": `{"site":5,"type":"media","name":"m","url":"https://shop.de/","value":90000,"props":{"action":"time"}}`,
		"user id over 200 chars": `{"site":5,"type":"pageview","url":"https://shop.de/","uid":"` + strings.Repeat("x", 201) + `"}`,
	} {
		if rec := h.do(http.MethodPost, body, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, rec.Code)
		}
	}
}

func (h *harness) last() event.Raw {
	h.pub.mu.Lock()
	defer h.pub.mu.Unlock()
	return h.pub.evs[len(h.pub.evs)-1]
}
