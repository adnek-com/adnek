package enrich

import (
	"maps"
	"net/url"
	"strings"

	"github.com/adnek-com/adnek/internal/event"
)

// campaignParams lists, per UTM field, the URL parameters that fill it, highest precedence first:
// utm_* (Google), mtm_* (Matomo Tag Manager / Matomo 4+), pk_* (Matomo legacy). Each field is resolved
// on its own, so utm_source=a&mtm_campaign=b gives source a and campaign b. Campaign ids (utm_id,
// mtm_cid, pk_cid) have no column of their own: they name the campaign only when no name is given.
var campaignParams = [5][]string{
	{"utm_source", "mtm_source", "pk_source"},
	{"utm_medium", "mtm_medium", "pk_medium"},
	{"utm_campaign", "mtm_campaign", "pk_campaign", "utm_id", "mtm_cid", "pk_cid"},
	{"utm_term", "mtm_keyword", "pk_kwd"},
	{"utm_content", "mtm_content"},
}

// setCampaign fills the UTM fields of ev from the page URL's query q. Without any campaign parameter in
// the URL, the Matomo tracker's stored attribution campaign (_rcn/_rck, see event.Raw) fills campaign and term.
func setCampaign(ev *event.Event, q url.Values, r event.Raw) {
	var v [5]string
	for i, keys := range campaignParams {
		for _, k := range keys {
			if v[i] = strings.TrimSpace(q.Get(k)); v[i] != "" {
				break
			}
		}
	}
	if v == [5]string{} {
		v[2], v[3] = strings.TrimSpace(r.Campaign), strings.TrimSpace(r.CampaignKeyword)
	}
	ev.UTMSource, ev.UTMMedium, ev.UTMCampaign, ev.UTMTerm, ev.UTMContent = v[0], v[1], v[2], v[3], v[4]
}

// PropInstallReferrer is the prop in which an app SDK sends the campaign parameters of the store's install referrer
// with app_install (the Android SDK: Google Play's, docs/tracking/mobile-apps.md). It is read here and never stored.
const PropInstallReferrer = "install_referrer"

// setInstallCampaign fills the UTM fields of an app_install whose URL carried no campaign from the install
// referrer's query and removes the prop. Play's own value for installs without a campaign link
// (utm_source=google-play&utm_medium=organic) is no campaign: such installs stay direct.
func setInstallCampaign(ev *event.Event) {
	ref, ok := ev.Props[PropInstallReferrer]
	if !ok {
		return
	}
	ev.Props = maps.Clone(ev.Props)
	delete(ev.Props, PropInstallReferrer)
	if ev.Type != event.TypeAppInstall || ev.UTMSource != "" || ev.UTMCampaign != "" || ev.UTMMedium != "" {
		return
	}
	q, _ := url.ParseQuery(ref) // the parameters that parse
	var c event.Event
	setCampaign(&c, q, event.Raw{})
	if strings.EqualFold(c.UTMSource, "google-play") && strings.EqualFold(c.UTMMedium, "organic") && c.UTMCampaign == "" {
		return
	}
	ev.UTMSource, ev.UTMMedium, ev.UTMCampaign, ev.UTMTerm, ev.UTMContent = c.UTMSource, c.UTMMedium, c.UTMCampaign, c.UTMTerm, c.UTMContent
}
