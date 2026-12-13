package collector

import (
	"encoding/json"
	"image/gif"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

func (h *harness) matomo(method, target, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.RemoteAddr = "198.51.100.23:5555"
	req.Header.Set("User-Agent", chromeUA)
	if body != "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

func TestMatomoMapping(t *testing.T) {
	const base = "idsite=1&rec=1&url=https%3A%2F%2Fshop.de%2Fp&urlref=https%3A%2F%2Fgoogle.com%2F&res=1920x1080&_id=0123456789ABCDEF&uid=alice%40x.de&cip=1.2.3.4&cdt=2020-01-01&cid=ffffffffffffffff&send_image=0"
	pv := payload{WireEvent: event.WireEvent{Site: 1, Type: "pageview", URL: "https://shop.de/p", Ref: "https://google.com/", Screen: "1920x1080", Lang: "de-DE"}}
	with := func(f func(*payload)) payload { p := pv; f(&p); return p }
	for _, tc := range []struct {
		name, q string
		want    payload
		reason  string
		err     bool
	}{
		{"pageview", base + "&action_name=Pricing", with(func(p *payload) { p.Title = "Pricing" }), "", false},
		{"consent uses _id and uid", base + "&consent=1", with(func(p *payload) { p.Consent, p.VID, p.UID = true, "0123456789abcdef", "alice@x.de" }), "", false},
		{"lang param wins", base + "&lang=fr", with(func(p *payload) { p.Lang = "fr" }), "", false},
		{"bad res dropped", strings.Replace(base, "res=1920x1080", "res=huge", 1), with(func(p *payload) { p.Screen = "" }), "", false},
		{"ua override", base + "&ua=Mozilla%2F5.0+Firefox", with(func(p *payload) { p.ua = "Mozilla/5.0 Firefox" }), "", false},
		{"event", base + "&e_c=Video&e_a=Play&e_n=intro.mp4&e_v=12.5&ca=1", with(func(p *payload) {
			p.Type, p.Name, p.Value = "event", "Video/Play", 12.5
			p.Props = map[string]string{"category": "Video", "action": "Play", "name": "intro.mp4"}
		}), "", false},
		{"event NaN value", base + "&e_c=a&e_a=b&e_v=NaN", with(func(p *payload) {
			p.Type, p.Name, p.Props = "event", "a/b", map[string]string{"category": "a", "action": "b"}
		}), "", false},
		{"outlink", base + "&link=https%3A%2F%2Fother.de%2Fx&ca=1", with(func(p *payload) { p.Type, p.Name = "outlink", "https://other.de/x" }), "", false},
		{"download", base + "&download=https%3A%2F%2Fshop.de%2Fa.pdf&ca=1", with(func(p *payload) { p.Type, p.Name = "download", "https://shop.de/a.pdf" }), "", false},
		{"goal", base + "&idgoal=3&revenue=9.99", with(func(p *payload) {
			p.Type, p.Name, p.Value, p.Props = "event", "goal:3", 9.99, map[string]string{"goal_id": "3"}
		}), "", false},
		{"site search", base + "&search=shoes&search_cat=all&search_count=4", with(func(p *payload) {
			p.Props = map[string]string{"search": "shoes", "search_cat": "all", "search_count": "4"}
		}), "", false},
		{"dimensions", base + "&dimension1=pro&dimension12=de&dimensionx=no&dimension2=", with(func(p *payload) {
			p.Props = map[string]string{"dimension1": "pro", "dimension12": "de"}
		}), "", false},
		{"attribution campaign", base + "&_rcn=Spring&_rck=shoes", with(func(p *payload) { p.rcn, p.rck = "Spring", "shoes" }), "", false},
		{"404 title convention", base + "&action_name=404%2FURL+%3D+%252Fx%2FFrom+%3D+", with(func(p *payload) {
			p.Title, p.Props = "404/URL = %2Fx/From = ", map[string]string{"status": "404"}
		}), "", false},
		{"ping", base + "&ping=1&action_name=x&dimension1=pro", with(func(p *payload) { p.Type = "page_engagement" }), "", false},
		{"uadata", base + "&uadata=" + url.QueryEscape(`{"platform":"Windows","platformVersion":"15.0.0","model":""}`), with(func(p *payload) {
			p.UAData = &event.Hints{Platform: "Windows", PlatformVersion: "15.0.0"}
		}), "", false},
		{"ecommerce order", base + "&idgoal=0&ec_id=A1&revenue=30.5&ec_st=25&ec_tx=4.5&ec_sh=3&ec_dt=2&ec_items=" +
			url.QueryEscape(`[["S1","Mug","[\"Kitchen\",\"Sale\"]",12.5,2],["S2","Tea","Food","5.5","x"],["","no sku"],[7]]`),
			with(func(p *payload) {
				p.Type, p.OrderID, p.Revenue, p.Subtotal, p.Tax, p.Shipping, p.Discount = "order", "A1", 30.5, 25, 4.5, 3, 2
				p.Items = []event.Item{{SKU: "S1", Name: "Mug", Category: "Kitchen", Price: 12.5, Quantity: 2},
					{SKU: "S2", Name: "Tea", Category: "Food", Price: 5.5, Quantity: 1}, {SKU: "7", Quantity: 1}}
			}), "", false},
		{"cart update", base + "&idgoal=0&revenue=9&ec_items=%5B%5D", with(func(p *payload) { p.Type, p.Revenue = "cart_update", 9 }), "", false},
		{"product view", base + "&_pks=S1&_pkn=Mug&_pkc=Kitchen&_pkp=12.5", with(func(p *payload) {
			p.Items = []event.Item{{SKU: "S1", Name: "Mug", Category: "Kitchen", Price: 12.5, Quantity: 1}}
		}), "", false},
		{"category page view", base + "&_pkc=Kitchen", pv, "", false},
		{"content impression", base + "&c_n=Banner&c_p=img.png&ca=1", with(func(p *payload) {
			p.Type, p.Props = "content_impression", map[string]string{"content_name": "Banner", "content_piece": "img.png"}
		}), "", false},
		{"content interaction", base + "&c_n=Banner&c_t=%2Fsale&c_i=click&ca=1", with(func(p *payload) {
			p.Type, p.Props = "content_interaction", map[string]string{"content_name": "Banner", "content_target": "/sale"}
		}), "", false},
		{"other custom action", base + "&ma_id=x&ca=1", payload{}, "unsupported", false},
		{"bot ua param", base + "&ua=Googlebot%2F2.1", payload{}, "bot", false},
		{"no rec", strings.Replace(base, "rec=1", "rec=0", 1), payload{}, "", true},
		{"no idsite", strings.Replace(base, "idsite=1", "idsite=abc", 1), payload{}, "", true},
		{"event without action", base + "&e_c=Video", payload{}, "", true},
		{"bad idgoal", base + "&idgoal=x", payload{}, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, err := url.ParseQuery(tc.q)
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodGet, "/matomo.php", nil)
			r.Header.Set("User-Agent", chromeUA)
			r.Header.Set("Accept-Language", "de-DE,de;q=0.9,en;q=0.8")
			got, reason, err := fromMatomo(r, q)
			if (err != nil) != tc.err || reason != tc.reason {
				t.Fatalf("reason %q err %v, want reason %q err %v", reason, err, tc.reason, tc.err)
			}
			if !tc.err && tc.reason == "" && !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestMatomoResponses(t *testing.T) {
	const hit = "idsite=1&rec=1&url=https%3A%2F%2Fshop.de%2F&action_name=Home"
	h := newHarness(t)

	// Image request: Matomo's default answer is a 1×1 GIF.
	rec := h.matomo(http.MethodGet, "/matomo.php?"+hit, "", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/gif" {
		t.Fatalf("GET: status %d type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if img, err := gif.Decode(rec.Body); err != nil || img.Bounds().Dx() != 1 || img.Bounds().Dy() != 1 {
		t.Fatalf("not a 1x1 GIF: %v", err)
	}
	// matomo.js: form POST with send_image=0 and credentials → 204, origin echoed.
	rec = h.matomo(http.MethodPost, "/piwik.php", hit+"&send_image=0", map[string]string{"Origin": "https://shop.de"})
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "https://shop.de" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("POST: status %d headers %v", rec.Code, rec.Header())
	}
	// Body params win over query params (PHP $_POST over $_GET).
	h.matomo(http.MethodPost, "/matomo.php?idsite=2&rec=1&url=https%3A%2F%2Fx.de%2F", hit+"&send_image=0", nil)
	if len(h.pub.evs) != 3 || h.pub.evs[2].SiteID != 1 || h.pub.evs[0].Title != "Home" || h.pub.evs[0].OrgID != 9 {
		t.Fatalf("published %+v", h.pub.evs)
	}

	rec = h.matomo(http.MethodOptions, "/matomo.php", "", map[string]string{"Origin": "https://shop.de", "Access-Control-Request-Method": "POST"})
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "https://shop.de" {
		t.Errorf("preflight: %d %v", rec.Code, rec.Header())
	}
	h.mux.Handle("/", http.NotFoundHandler())
	if rec := h.matomo(http.MethodPut, "/matomo.php", "", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT: status %d", rec.Code)
	}
	for name, q := range map[string]string{
		"unknown site": "idsite=99&rec=1&url=https%3A%2F%2Fa.de%2F",
		"relative url": "idsite=1&rec=1&url=%2Fp",
		"no rec":       "idsite=1&url=https%3A%2F%2Fa.de%2F",
	} {
		if rec := h.matomo(http.MethodGet, "/matomo.php?"+q, "", nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, rec.Code)
		}
	}
	// Bots and unsupported hits answer like accepted ones and publish nothing.
	before := len(h.pub.evs)
	for _, q := range []string{hit + "&ma_id=x&ca=1", hit + "&ua=curl%2F8"} {
		if rec := h.matomo(http.MethodGet, "/matomo.php?"+q+"&send_image=0", "", nil); rec.Code != http.StatusNoContent {
			t.Errorf("%s: status %d, want 204", q, rec.Code)
		}
	}
	if rec := h.matomo(http.MethodGet, "/matomo.php?"+hit, "", map[string]string{"User-Agent": "Googlebot"}); rec.Code != http.StatusOK {
		t.Errorf("bot header: status %d", rec.Code)
	}
	if len(h.pub.evs) != before {
		t.Errorf("dropped hits published %d events", len(h.pub.evs)-before)
	}
}

func TestMatomoBulk(t *testing.T) {
	h := newHarness(t)
	bulk := `{"requests":["?idsite=1&rec=1&url=https%3A%2F%2Fshop.de%2F&action_name=A",
		"https://stats.example/matomo.php?idsite=2&rec=1&url=https%3A%2F%2Fb.de%2F&e_c=c&e_a=a&ca=1",
		"?idsite=99&rec=1&url=https%3A%2F%2Fshop.de%2F",
		"?idsite=1&rec=1&url=https%3A%2F%2Fshop.de%2F&ping=1"],"send_image":0}`
	rec := h.matomo(http.MethodPost, "/matomo.php", bulk, nil)
	var res struct {
		Status           string
		Tracked, Invalid int
	}
	if rec.Code != http.StatusOK || json.NewDecoder(rec.Body).Decode(&res) != nil || res.Status != "success" || res.Tracked != 3 || res.Invalid != 1 || len(h.pub.evs) != 3 {
		t.Fatalf("status %d result %+v", rec.Code, res)
	}
	if h.pub.evs[2].Type != "page_engagement" || h.pub.evs[0].Title != "A" || h.pub.evs[1].Name != "c/a" || h.pub.evs[1].SiteID != 2 {
		t.Fatalf("published %+v", h.pub.evs)
	}
	for name, body := range map[string]string{
		"malformed": `{"requests":`,
		"empty":     `{"requests":[]}`,
		"objects":   `{"requests":[{"idsite":1}]}`,
		"too many":  `{"requests":[` + strings.TrimSuffix(strings.Repeat(`"?idsite=1",`, 51), ",") + `]}`,
	} {
		if rec := h.matomo(http.MethodPost, "/matomo.php", body, nil); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, rec.Code)
		}
	}
	if rec := h.matomo(http.MethodPost, "/matomo.php", `{"requests":["?a=`+strings.Repeat("x", 70<<10)+`"]}`, nil); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("large body: status %d, want 413", rec.Code)
	}
}

// The site's privacy settings apply exactly as on /api/event.
func TestMatomoPrivacy(t *testing.T) {
	strict := sites.DefaultPrivacy()
	strict.ExcludedIPs = []string{"203.0.113.0/24"}
	strict.ExcludedUserAgents = []string{"uptimemonitor"}
	strict.ExcludedQueryParams = []string{"ref_id"}
	strict.StoreIPNone = true
	if err := strict.Validate(); err != nil {
		t.Fatal(err)
	}
	h := &harness{mux: http.NewServeMux(), pub: &fakePub{}}
	New(Options{Sites: fakeSites{1: {ID: 1, OrgID: 9, Privacy: &strict}}, Salts: &fakeSalts{}, Publisher: h.pub,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}).Routes(h.mux)

	q := "/matomo.php?idsite=1&rec=1&send_image=0&url=" + url.QueryEscape("https://a.de/p?x=1&email=a%40b.de&ref_id=7") +
		"&urlref=" + url.QueryEscape("https://b.de/?token=t")
	for name, hdr := range map[string]map[string]string{
		"DNT":          {"DNT": "1"},
		"GPC":          {"Sec-GPC": "1"},
		"excluded IP":  {"X-Test-Remote": "203.0.113.9"},
		"excluded UA":  {"User-Agent": chromeUA + " UptimeMonitor"},
		"ua param too": nil,
	} {
		target := q
		if name == "ua param too" {
			target += "&ua=" + url.QueryEscape(chromeUA+" UptimeMonitor")
		}
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.RemoteAddr = "198.51.100.1:1"
		req.Header.Set("User-Agent", chromeUA)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		if ip := req.Header.Get("X-Test-Remote"); ip != "" {
			req.RemoteAddr = ip + ":1"
		}
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent || len(h.pub.evs) != 0 {
			t.Fatalf("%s: status %d, published %d", name, rec.Code, len(h.pub.evs))
		}
	}
	h.matomo(http.MethodGet, q+"&link="+url.QueryEscape("https://c.de/?session=s&k=v"), "", nil)
	h.matomo(http.MethodGet, q, "", nil)
	if len(h.pub.evs) != 2 {
		t.Fatalf("published %d, want 2", len(h.pub.evs))
	}
	if e := h.pub.evs[0]; e.Name != "https://c.de/?k=v" || e.Type != "outlink" {
		t.Errorf("outlink name %q", e.Name)
	}
	if e := h.pub.evs[1]; e.URL != "https://a.de/p?x=1" || e.Referrer != "https://b.de/" || e.IP != "" {
		t.Errorf("url %q ref %q ip %q", e.URL, e.Referrer, e.IP)
	}
}

// Requests recorded from the real matomo.js are replayed against the handler (testdata/matomo-js.tsv).
func TestMatomoJSFixtures(t *testing.T) {
	data, err := os.ReadFile("testdata/matomo-js.tsv")
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 5 {
			t.Fatalf("line %d: %d fields", i+1, len(f))
		}
		before := len(h.pub.evs)
		rec := h.matomo(f[2], f[3], f[4], map[string]string{"Origin": "http://localhost:8103"})
		if want := map[bool]int{true: http.StatusOK, false: http.StatusNoContent}[f[4] != ""]; rec.Code != want {
			t.Fatalf("line %d: status %d, want %d: %s", i+1, rec.Code, want, rec.Body)
		}
		got := h.pub.evs[before:]
		if f[0] == "-" {
			if len(got) != 0 {
				t.Errorf("line %d: published %+v, want dropped", i+1, got)
			}
			continue
		}
		types, names := strings.Split(f[0], ","), strings.Split(f[1], ",")
		if len(got) != len(types) {
			t.Fatalf("line %d: published %d events, want %d", i+1, len(got), len(types))
		}
		for j, e := range got {
			if e.Type != types[j] || e.Name != names[j] || e.SiteID != 1 || e.Props["dimension1"] != "pro" || e.Screen != "1920x1080" {
				t.Errorf("line %d: %+v, want %s %q", i+1, e, types[j], names[j])
			}
			if strings.Contains(e.URL, "email") || strings.Contains(e.URL, "a%40b.de") {
				t.Errorf("line %d: email param not stripped: %s", i+1, e.URL)
			}
			if consented := strings.Contains(f[3], "consent=1"); e.Consent != consented || (e.VisitorID == 0xce472103fd5778e3) != consented {
				t.Errorf("line %d: consent %v vid %x; the _id is used only with consent=1", i+1, e.Consent, e.VisitorID)
			}
		}
	}
}
