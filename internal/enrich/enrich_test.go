package enrich

import (
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestChannel(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		ref, page, src, med, campaign string
		want                          string
	}{
		{"utm ai host", "google.com", "shop.de", "chatgpt.com", "", "", ChannelAIAssistant},
		{"utm ai name", "", "shop.de", "Perplexity", "", "", ChannelAIAssistant},
		{"email medium", "", "shop.de", "newsletter", "EMAIL", "", ChannelEmail},
		{"utm campaign only", "", "shop.de", "", "", "spring", ChannelCampaign},
		{"utm source wins over referrer", "facebook.com", "shop.de", "fb", "cpc", "", ChannelCampaign},
		{"no referrer", "", "shop.de", "", "", "", ChannelDirect},
		{"same host www", "www.shop.de", "shop.de", "", "", "", ChannelDirect},
		{"subdomain of page", "blog.shop.de", "shop.de", "", "", "", ChannelDirect},
		{"ai referrer", "chatgpt.com", "shop.de", "", "", "", ChannelAIAssistant},
		{"gemini before google search", "gemini.google.com", "shop.de", "", "", "", ChannelAIAssistant},
		{"google ccTLD", "www.google.co.uk", "shop.de", "", "", "", ChannelSearch},
		{"google de", "google.de", "shop.de", "", "", "", ChannelSearch},
		{"bing", "www.bing.com", "shop.de", "", "", "", ChannelSearch},
		{"brave search", "search.brave.com", "shop.de", "", "", "", ChannelSearch},
		{"yahoo subdomain", "de.search.yahoo.com", "shop.de", "", "", "", ChannelSearch},
		{"facebook link shim", "l.facebook.com", "shop.de", "", "", "", ChannelSocial},
		{"t.co", "t.co", "shop.de", "", "", "", ChannelSocial},
		{"pinterest ccTLD", "pinterest.de", "shop.de", "", "", "", ChannelSocial},
		{"not a brand lookalike", "google.example.com", "shop.de", "", "", "", ChannelOtherWebsites},
		{"googleusercontent", "googleusercontent.com", "shop.de", "", "", "", ChannelOtherWebsites},
		{"other site", "heise.de", "shop.de", "", "", "", ChannelOtherWebsites},
		{"parent of page is external", "shop.de", "blog.shop.de", "", "", "", ChannelOtherWebsites},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Channel(tc.ref, tc.page, tc.src, tc.med, tc.campaign); got != tc.want {
				t.Errorf("Channel(%q,%q,%q,%q,%q) = %q, want %q", tc.ref, tc.page, tc.src, tc.med, tc.campaign, got, tc.want)
			}
		})
	}
}

func TestEnrichURLAndUA(t *testing.T) {
	e, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()

	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r := event.Raw{
		EventID: uuid.New(), OrgID: 7, SiteID: 3, Timestamp: ts, Type: event.TypePageview, VisitorID: 42,
		URL:       "https://WWW.Shop.de/pricing?utm_source=Newsletter&utm_medium=email&utm_campaign=jan&utm_term=t&utm_content=c#top",
		Referrer:  "https://mail.example.org/inbox",
		UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		IP:        "203.0.113.0", Props: map[string]string{"plan": "pro"}, Consent: true,
	}
	ev := e.Enrich(r)
	want := map[string][2]string{
		"Host": {ev.Host, "shop.de"}, "Path": {ev.Path, "/pricing"}, "ReferrerHost": {ev.ReferrerHost, "mail.example.org"},
		"UTMSource": {ev.UTMSource, "Newsletter"}, "UTMMedium": {ev.UTMMedium, "email"}, "UTMCampaign": {ev.UTMCampaign, "jan"},
		"UTMTerm": {ev.UTMTerm, "t"}, "UTMContent": {ev.UTMContent, "c"}, "Channel": {ev.Channel, ChannelEmail},
		"Browser": {ev.Browser, "Chrome"}, "BrowserVersion": {ev.BrowserVersion, "131"}, "OS": {ev.OS, "Windows"},
		"DeviceType": {ev.DeviceType, "desktop"}, "Country": {ev.Country, ""},
	}
	for f, v := range want {
		if v[0] != v[1] {
			t.Errorf("%s = %q, want %q", f, v[0], v[1])
		}
	}
	if ev.OrgID != 7 || ev.SiteID != 3 || ev.VisitorID != 42 || ev.EventID != r.EventID || !ev.Timestamp.Equal(ts) ||
		ev.Props["plan"] != "pro" || !ev.Consent || ev.SessionID != 0 {
		t.Errorf("passthrough fields wrong: %+v", ev)
	}

	if got := e.Enrich(event.Raw{URL: "https://shop.de"}).Path; got != "/" {
		t.Errorf("empty path = %q, want /", got)
	}
}

func TestDeviceType(t *testing.T) {
	e, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, ua, want string }{
		{"windows chrome", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", "desktop"},
		{"mac safari", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Safari/605.1.15", "desktop"},
		{"linux firefox", "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0", "desktop"},
		{"iphone", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_6 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Mobile/15E148 Safari/604.1", "mobile"},
		{"android phone", "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36", "mobile"},
		{"ipad", "Mozilla/5.0 (iPad; CPU OS 17_6 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Mobile/15E148 Safari/604.1", "tablet"},
		{"android tablet", "Mozilla/5.0 (Linux; Android 13; SM-X710) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36", "tablet"},
		{"googlebot", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)", "bot"},
		{"empty", "", "desktop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := e.Enrich(event.Raw{UserAgent: tc.ua}).DeviceType; got != tc.want {
				t.Errorf("device type = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNewBadGeoPath(t *testing.T) {
	if _, err := New(t.TempDir() + "/missing.mmdb"); err == nil {
		t.Fatal("want error for missing geoip db")
	}
}

func TestRegionCode(t *testing.T) {
	for _, tc := range []struct{ country, iso, name, want string }{
		{"DE", "BY", "Bavaria", "DE-BY"},         // MaxMind: iso_code wins
		{"DE", "", "Bavaria", "DE-BY"},           // DB-IP Lite: name table
		{"DE", "", "Baden-Wurttemberg", "DE-BW"}, // DB-IP spelling variant
		{"DE", "", "Free and Hanseatic City of Hamburg", "DE-HH"},
		{"AT", "", "State of Vienna", "AT-9"},
		{"CH", "", "Saint Gall", "CH-SG"},
		{"US", "", "District of Columbia", "US-DC"},
		{"FR", "", "Île-de-France", "Île-de-France"}, // no table: the name, as before
		{"", "BY", "Bavaria", "Bavaria"},
		{"DE", "", "", ""},
	} {
		if got := regionCode(tc.country, tc.iso, tc.name); got != tc.want {
			t.Errorf("regionCode(%q,%q,%q) = %q, want %q", tc.country, tc.iso, tc.name, got, tc.want)
		}
	}
	for k, v := range subdivisionCodes {
		if len(k) < 4 || k[2] != '|' || v == "" || len(v) > 3 {
			t.Errorf("bad table entry %q: %q", k, v)
		}
	}
}

// TestGeoDBIP runs against the real DB-IP City Lite file when `make geoip` has fetched it.
func TestGeoDBIP(t *testing.T) {
	path := os.Getenv("ADNEK_GEOIP_PATH")
	if path == "" {
		path = "../../data/geoip/dbip-city-lite.mmdb"
	}
	if _, err := os.Stat(path); err != nil {
		t.Skip("no GeoIP database (run make geoip)")
	}
	e, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for ip, want := range map[string][2]string{
		"8.8.8.8":    {"US", "US-CA"},
		"91.0.0.0":   {"DE", "DE-NW"},
		"130.60.0.0": {"CH", "CH-ZH"},
	} {
		ev := e.Enrich(event.Raw{IP: ip})
		if ev.Country != want[0] || ev.Region != want[1] || ev.City == "" {
			t.Errorf("%s: country %q region %q city %q, want %v", ip, ev.Country, ev.Region, ev.City, want)
		}
	}
}

// hostsOf is an InternalHosts over a fixed site list (the registry in production).
type hostsOf []sites.Site

func (h hostsOf) InternalReferrer(orgID, siteID uint32, ref string) (bool, bool) {
	for _, s := range h {
		if s.ID == siteID && s.OrgID == orgID {
			return sites.InternalReferrer(s, h, ref), true
		}
	}
	return false, false
}

// T-02: a sibling subdomain, an allowed host or an excluded referrer is no referral; another org site stays one.
func TestEnrichInternalReferrer(t *testing.T) {
	e, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	e.UseInternalHosts(hostsOf{
		{ID: 1, OrgID: 7, Domain: "example.com", Privacy: &sites.Privacy{AllowedHosts: []string{"shop.example.net"},
			ReferralExclusions: []string{"accounts.google.com"}}},
		{ID: 2, OrgID: 7, Domain: "docs.example.com"},
	})
	for _, c := range []struct{ page, ref, utm, want string }{
		{"https://app.example.com/", "https://www.example.com/pricing", "", ChannelDirect},
		{"https://app.example.com/", "https://shop.example.net/cart", "", ChannelDirect},
		{"https://example.com/", "https://accounts.google.com/o/oauth2", "", ChannelDirect}, // would be search
		{"https://example.com/", "https://www.google.com/", "", ChannelSearch},
		{"https://example.com/", "https://docs.example.com/", "", ChannelOtherWebsites},                 // own_websites at query time
		{"https://example.com/", "https://www.example.com/", "?utm_source=newsletter", ChannelCampaign}, // campaigns win
	} {
		ev := e.Enrich(event.Raw{OrgID: 7, SiteID: 1, URL: c.page + c.utm, Referrer: c.ref})
		if ev.Channel != c.want {
			t.Errorf("page %s ref %s: channel %q, want %q", c.page, c.ref, ev.Channel, c.want)
		}
	}
	// Unknown site: the page-host rule.
	if ev := e.Enrich(event.Raw{OrgID: 7, SiteID: 9, URL: "https://app.example.com/", Referrer: "https://www.example.com/"}); ev.Channel != ChannelOtherWebsites {
		t.Errorf("unknown site: channel %q, want website", ev.Channel)
	}
	if got := Channel("www.example.com", "app.example.com", "", "", ""); got != ChannelOtherWebsites {
		t.Errorf("Channel without site context = %q, want website (no site hosts known)", got)
	}
}
