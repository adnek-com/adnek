package collector

import (
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/privacy"
	"github.com/adnek-com/adnek/internal/sites"
)

// Cross-site visitors: included sites share cookieless ids, the cross-domain parameter and user-id
// hashes; a site that is not included keeps exactly the ids it had before.
func TestCrossSiteIdentity(t *testing.T) {
	h := newHarness(t)
	h.mux = http.NewServeMux()
	priv := sites.DefaultPrivacy()
	priv.UserIDEnabled = true // cross_domain_linking stays off: the org's consented switch links the domains
	shared := &sites.CrossSiteIdentity{OrgID: 9, CrossSiteVisitors: sites.CrossSiteVisitors{Cookieless: true, Consented: true, UserIDs: true}}
	key := []byte("0123456789abcdef0123456789abcdef")
	New(Options{
		Sites: fakeSites{
			1: {ID: 1, OrgID: 9, Domain: "blog.de", Privacy: &priv, Identity: shared},
			2: {ID: 2, OrgID: 9, Domain: "shop.de", Privacy: &priv, Identity: shared},
			3: {ID: 3, OrgID: 9, Domain: "other.de", Privacy: &priv},
		},
		Salts: h.salts, Publisher: h.pub, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return h.now }, UserIDKey: key,
	}).Routes(h.mux)
	send := func(site int, url, extra string) (uint64, string) {
		t.Helper()
		body := `{"site":` + strconv.Itoa(site) + `,"type":"pageview","url":"` + url + `"` + extra + `}`
		if rec := h.do(http.MethodPost, body, nil); rec.Code != http.StatusAccepted {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		ev := h.last()
		return ev.VisitorID, ev.UserID
	}

	blog, _ := send(1, "https://blog.de/", "")
	shop, _ := send(2, "https://shop.de/", "")
	other, _ := send(3, "https://other.de/", "")
	if blog != shop {
		t.Error("cookieless ids must be shared across included sites on the same day")
	}
	salt, _ := h.salts.DailySalt(t.Context(), h.now)
	ip := netip.MustParseAddr("198.51.100.23")
	if other != visitorID(salt, 3, ip, chromeUA) || other == blog {
		t.Error("a site that is not included must keep its site-scoped id")
	}
	if blog == visitorID(salt, 9, ip, chromeUA) || blog != orgVisitorID(salt, 9, ip, chromeUA) {
		t.Error("an org id must not equal the id of the site with the same number")
	}

	_, uBlog := send(1, "https://blog.de/", `,"consent":true,"vid":"0123456789abcdef","uid":"alice"`)
	_, uShop := send(2, "https://shop.de/", `,"consent":true,"vid":"00000000000000cd","uid":"alice"`)
	_, uOther := send(3, "https://other.de/", `,"consent":true,"vid":"0123456789abcdef","uid":"alice"`)
	if uBlog == "" || uBlog != uShop || uBlog != privacy.OrgUserIDHash(key, 9, "alice") {
		t.Errorf("user ids must hash per org: %q %q", uBlog, uShop)
	}
	if uOther != privacy.UserIDHash(key, 3, "alice") {
		t.Error("a site that is not included must keep its per-site user-id hash")
	}

	xd := "&adnek_xd=0123456789abcdef." + strconv.FormatInt(h.now.Add(-time.Minute).Unix(), 36)
	if got, _ := send(2, "https://shop.de/?a=1"+xd, `,"consent":true,"vid":"00000000000000cd"`); got != 0x0123456789abcdef {
		t.Errorf("an included site must adopt the consented id of adnek_xd, got %x", got)
	}
	if got, _ := send(3, "https://other.de/?a=1"+xd, `,"consent":true,"vid":"00000000000000cd"`); got != 0xcd {
		t.Errorf("a site that is not included, without linking, must ignore adnek_xd, got %x", got)
	}

	h.now = h.now.Add(24 * time.Hour)
	if next, _ := send(1, "https://blog.de/", ""); next == blog {
		t.Error("the shared cookieless id must rotate daily")
	}
}

func TestAttachCrossSitePausesConflictingPresets(t *testing.T) {
	std, cnil := sites.DefaultPrivacy(), sites.DefaultPrivacy()
	p, _ := sites.PresetByID("cnil")
	cnil.ApplyPreset(p)
	list := []sites.Site{{ID: 1, OrgID: 9, Privacy: &std, CrossSite: true}, {ID: 2, OrgID: 9, Privacy: &cnil, CrossSite: true},
		{ID: 3, OrgID: 8, Privacy: &std, CrossSite: true}, {ID: 4, OrgID: 9, Kind: sites.KindGroup, CrossSite: true}}
	sites.AttachCrossSite(list, map[uint32]sites.CrossSiteVisitors{9: {Cookieless: true}})
	if list[0].Identity == nil || list[0].Identity.OrgID != 9 {
		t.Error("an included standard site must share identity")
	}
	if list[1].Identity != nil {
		t.Error("a CNIL-exemption site must be paused")
	}
	if list[2].Identity != nil {
		t.Error("a site of an org with the setting off must not share")
	}
	if list[3].Identity != nil {
		t.Error("groups are never tracked")
	}
}
