// Package enrich turns raw collector events into analytics rows: URL/UTM parsing,
// referrer channel, user agent (device/OS/browser) and optional GeoIP.
package enrich

import (
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"sync"

	"github.com/oschwald/maxminddb-golang/v2"
	"github.com/ua-parser/uap-go/uaparser"

	"github.com/adnek-com/adnek/internal/event"
)

// Channels.
const (
	ChannelDirect        = "direct"
	ChannelSearch        = "search"
	ChannelSocial        = "social"
	ChannelAIAssistant   = "ai_assistant"
	ChannelCampaign      = "campaign"
	ChannelEmail         = "email"
	ChannelOtherWebsites = "other_websites" // "website" before 0.1.0 (still in stored visits, semantic.channelStored)
)

// InternalHosts decides whether a referrer host is internal to a site (e.g. *sites.Registry, sites.InternalReferrer):
// the site's own hosts, its registrable domain, its allowed hosts and its referral exclusions. known is false for a
// site it does not know; the referrer is then compared with the page host only.
type InternalHosts interface {
	InternalReferrer(orgID, siteID uint32, ref string) (internal, known bool)
}

// Enricher is safe for concurrent use.
type Enricher struct {
	ua       *uaparser.Parser
	geoMu    sync.RWMutex      // guards geo: KeepGeoIP replaces it while events are enriched
	geo      *maxminddb.Reader // nil when geo enrichment is disabled or not loaded yet
	internal InternalHosts     // nil: a referrer is internal only on the page host or a subdomain of it
}

// UseInternalHosts makes the referrers h calls internal count as direct (no self-referrals). Call it before the
// first Enrich.
func (e *Enricher) UseInternalHosts(h InternalHosts) { e.internal = h }

// New builds an Enricher with the embedded ua-parser definitions. geoIPPath ("" = disabled)
// points to a MaxMind/DB-IP city MMDB file.
func New(geoIPPath string) (*Enricher, error) {
	p, err := uaparser.New()
	if err != nil {
		return nil, fmt.Errorf("ua parser: %w", err)
	}
	e := &Enricher{ua: p}
	if geoIPPath != "" {
		if err := e.LoadGeoIP(geoIPPath); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// Close releases the GeoIP database.
func (e *Enricher) Close() error {
	e.geoMu.Lock()
	defer e.geoMu.Unlock()
	if e.geo == nil {
		return nil
	}
	return e.geo.Close()
}

// Enrich fills every Event field except SessionID.
func (e *Enricher) Enrich(r event.Raw) event.Event {
	ev := event.Event{
		OrgID: r.OrgID, SiteID: r.SiteID, Timestamp: r.Timestamp, EventID: r.EventID, VisitorID: r.VisitorID,
		Type: r.Type, Name: r.Name, URL: r.URL, Title: r.Title, Referrer: r.Referrer,
		Screen: r.Screen, Language: r.Language, Value: r.Value, Props: r.Props, Consent: r.Consent, Ecommerce: r.Ecommerce,
		UserID: r.UserID, DurationMS: r.DurationMS, AIAgent: r.AIAgent, SDK: r.SDK,
		Path: "/",
	}
	if u, err := url.Parse(r.URL); err == nil {
		ev.Host = normHost(u.Hostname())
		if u.Path != "" {
			ev.Path = u.Path
		}
		setCampaign(&ev, u.Query(), r) // campaign.go: utm_* > mtm_* > pk_* > Matomo _rcn/_rck
	}
	setInstallCampaign(&ev) // campaign.go: an install without a campaign URL takes the store referrer's
	if r.Referrer != "" {
		if u, err := url.Parse(r.Referrer); err == nil {
			ev.ReferrerHost = normHost(u.Hostname())
		}
	}
	internal := onHost(ev.Host)
	if e.internal != nil {
		sameHost := internal
		internal = func(ref string) bool {
			if ref == ev.Host { // most referrers: navigation on the same host
				return true
			}
			if in, known := e.internal.InternalReferrer(r.OrgID, r.SiteID, ref); known {
				return in
			}
			return sameHost(ref)
		}
	}
	ev.Channel = classify(ev.ReferrerHost, ev.UTMSource, ev.UTMMedium, ev.UTMCampaign, internal)

	c := e.ua.Parse(r.UserAgent)
	ev.DeviceType = deviceType(c, r.UserAgent)
	ev.OS, ev.OSVersion = c.Os.Family, c.Os.ToVersionString()
	ev.Browser, ev.BrowserVersion = c.UserAgent.Family, c.UserAgent.Major
	ev.DeviceModel = deviceModel(c)
	applyHints(&ev, r.Hints) // hints.go: what UA reduction hides
	applyApp(&ev, r.App)     // apps.go: the app context wins over the user agent
	applyException(&ev, r.Stack)

	e.lookupGeo(r.IP, &ev)
	return ev
}

type geoRecord struct {
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
	Subdivisions []struct {
		ISOCode string `maxminddb:"iso_code"`
		Names   struct {
			EN string `maxminddb:"en"`
		} `maxminddb:"names"`
	} `maxminddb:"subdivisions"`
	City struct {
		Names struct {
			EN string `maxminddb:"en"`
		} `maxminddb:"names"`
	} `maxminddb:"city"`
}

// lookupGeo resolves the (already anonymised) IP; unknown or invalid IPs leave geo empty. Region is
// the ISO 3166-2 code where known (see regionCode); rows written before Dec 2026 hold the name.
func (e *Enricher) lookupGeo(ip string, ev *event.Event) {
	e.geoMu.RLock()
	defer e.geoMu.RUnlock()
	if e.geo == nil {
		return
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return
	}
	var rec geoRecord
	if err := e.geo.Lookup(addr).Decode(&rec); err != nil {
		return
	}
	ev.Country, ev.City = rec.Country.ISOCode, rec.City.Names.EN
	if len(rec.Subdivisions) > 0 {
		s := rec.Subdivisions[0]
		ev.Region = regionCode(ev.Country, s.ISOCode, s.Names.EN)
	}
}

var mobileOS = map[string]bool{
	"iOS": true, "Android": true, "Windows Phone": true, "BlackBerry OS": true,
	"KaiOS": true, "Firefox OS": true, "Symbian OS": true, "HarmonyOS": true,
}

func deviceType(c *uaparser.Client, ua string) string {
	switch {
	case c.Device.Family == "Spider":
		return "bot"
	case c.Device.Family == "iPad", strings.Contains(c.Device.Family, "Tablet"),
		c.Os.Family == "Android" && !strings.Contains(ua, "Mobile"):
		return "tablet"
	case mobileOS[c.Os.Family]:
		return "mobile"
	}
	return "desktop"
}

// Channel classifies traffic. Order: AI utm_source, email medium, other campaigns,
// direct/internal, then referrer lists (AI, search, social), else website.
func Channel(referrerHost, pageHost, utmSource, utmMedium, utmCampaign string) string {
	return classify(referrerHost, utmSource, utmMedium, utmCampaign, onHost(normHost(pageHost)))
}

// onHost is the default internal-referrer test: the page host or a subdomain of it.
func onHost(page string) func(ref string) bool {
	return func(ref string) bool { return ref == page || page != "" && strings.HasSuffix(ref, "."+page) }
}

// classify is Channel with the internal-referrer test internal (called with the normalised referrer host).
func classify(referrerHost, utmSource, utmMedium, utmCampaign string, internal func(ref string) bool) string {
	src := normHost(utmSource)
	switch {
	case src != "" && (aiSourceNames[src] || inSet(src, aiHosts)):
		return ChannelAIAssistant
	case strings.EqualFold(strings.TrimSpace(utmMedium), "email"):
		return ChannelEmail
	case src != "" || strings.TrimSpace(utmCampaign) != "":
		return ChannelCampaign
	}
	ref := normHost(referrerHost)
	switch {
	case ref == "" || internal(ref):
		return ChannelDirect
	case inSet(ref, aiHosts):
		return ChannelAIAssistant
	case inSet(ref, searchHosts) || hasBrand(ref, searchBrands):
		return ChannelSearch
	case inSet(ref, socialHosts) || hasBrand(ref, socialBrands):
		return ChannelSocial
	}
	return ChannelOtherWebsites
}

// normHost lowercases and strips a leading "www." and a trailing dot.
func normHost(h string) string {
	h = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
	return strings.TrimPrefix(h, "www.")
}

// inSet reports whether host or one of its parent domains is in set.
func inSet(host string, set map[string]bool) bool {
	for {
		if set[host] {
			return true
		}
		i := strings.IndexByte(host, '.')
		if i < 0 {
			return false
		}
		host = host[i+1:]
	}
}

// hasBrand reports whether host is [sub.]brand.tld where tld is one or two short
// labels (de, com, co.uk, com.br).
func hasBrand(host string, brands map[string]bool) bool {
	labels := strings.Split(host, ".")
	for i := 0; i < len(labels)-1; i++ {
		if !brands[labels[i]] {
			continue
		}
		tld := labels[i+1:]
		if len(tld) <= 2 && len(tld[0]) <= 3 && len(tld[len(tld)-1]) <= 3 {
			return true
		}
	}
	return false
}
