package collector

import (
	"net/url"

	"github.com/adnek-com/adnek/internal/sites"
)

// hostAllowed reports whether the page URL (validated as absolute http(s)) is on the site's domain, a subdomain
// or an allowed host of its privacy settings. Other hosts are dropped (reason "host"): a script cannot fill a
// site with pages of foreign hosts. It cannot stop a client that forges the URL; rate limits bound that.
func hostAllowed(site sites.Site, pageURL string) bool {
	u, err := url.Parse(pageURL)
	return err == nil && site.PrivacySettings().AllowsHost(site.Domain, u.Hostname())
}

// viaTrackingHost reports whether an event for site may arrive on reqHost (auth.RequestHost): always, unless the
// site is in strict mode, which accepts only its own verified tracking host (docs/tracking/multi-domain.md; a pending
// host leaves strict mode off, as the snippet still uses the adnek host). Dropped events get
// reason "tracking_host"; like every drop the client still sees 202.
func viaTrackingHost(site sites.Site, reqHost string) bool {
	host := site.ServedHost()
	return !site.TrackingHostStrict || host == "" || reqHost == host
}
