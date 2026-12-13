// Package enrich turns raw collector events into analytics rows: URL/UTM parsing,
// referrer channel, user agent (device/OS/browser) and optional GeoIP.
package enrich

import (
	"fmt"
	"net/netip"
	"net/url"
	"strings"

	"github.com/oschwald/maxminddb-golang/v2"
	"github.com/ua-parser/uap-go/uaparser"

	"github.com/adnek-com/adnek/internal/event"
)

// Channels.
const (
	ChannelDirect      = "direct"
	ChannelSearch      = "search"
	ChannelSocial      = "social"
	ChannelAIAssistant = "ai_assistant"
	ChannelCampaign    = "campaign"
	ChannelEmail       = "email"
	ChannelWebsite     = "website"
)

// Enricher is safe for concurrent use.
type Enricher struct {
	ua  *uaparser.Parser
	geo *maxminddb.Reader // nil when geo enrichment is disabled
}

// New builds an Enricher with the embedded ua-parser definitions. geoIPPath ("" = disabled)
// points to a MaxMind/DB-IP city MMDB file.
func New(geoIPPath string) (*Enricher, error) {
	p, err := uaparser.New()
	if err != nil {
		return nil, fmt.Errorf("ua parser: %w", err)
	}
	e := &Enricher{ua: p}
	if geoIPPath != "" {
		if e.geo, err = maxminddb.Open(geoIPPath); err != nil {
			return nil, fmt.Errorf("open geoip db: %w", err)
		}
	}
	return e, nil
}

// Close releases the GeoIP database.
func (e *Enricher) Close() error {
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
		UserID: r.UserID, DurationMS: r.DurationMS,
		Path: "/",
	}
	if u, err := url.Parse(r.URL); err == nil {
		ev.Host = normHost(u.Hostname())
		if u.Path != "" {
			ev.Path = u.Path
		}
		setCampaign(&ev, u.Query(), r) // campaign.go: utm_* > mtm_* > pk_* > Matomo _rcn/_rck
	}
	if r.Referrer != "" {
		if u, err := url.Parse(r.Referrer); err == nil {
			ev.ReferrerHost = normHost(u.Hostname())
		}
	}
	ev.Channel = Channel(ev.ReferrerHost, ev.Host, ev.UTMSource, ev.UTMMedium, ev.UTMCampaign)

	c := e.ua.Parse(r.UserAgent)
	ev.DeviceType = deviceType(c, r.UserAgent)
	ev.OS, ev.OSVersion = c.Os.Family, c.Os.ToVersionString()
	ev.Browser, ev.BrowserVersion = c.UserAgent.Family, c.UserAgent.Major
	ev.DeviceModel = deviceModel(c)
	applyHints(&ev, r.Hints) // hints.go: what UA reduction hides
	applyApp(&ev, r.App)     // apps.go: the app context wins over the user agent
	applyException(&ev, r.Stack)

	if e.geo != nil {
		e.lookupGeo(r.IP, &ev)
	}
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
	src := normHost(utmSource)
	switch {
	case src != "" && (aiSourceNames[src] || inSet(src, aiHosts)):
		return ChannelAIAssistant
	case strings.EqualFold(strings.TrimSpace(utmMedium), "email"):
		return ChannelEmail
	case src != "" || strings.TrimSpace(utmCampaign) != "":
		return ChannelCampaign
	}
	ref, page := normHost(referrerHost), normHost(pageHost)
	switch {
	case ref == "" || ref == page || page != "" && strings.HasSuffix(ref, "."+page):
		return ChannelDirect
	case inSet(ref, aiHosts):
		return ChannelAIAssistant
	case inSet(ref, searchHosts) || hasBrand(ref, searchBrands):
		return ChannelSearch
	case inSet(ref, socialHosts) || hasBrand(ref, socialBrands):
		return ChannelSocial
	}
	return ChannelWebsite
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
