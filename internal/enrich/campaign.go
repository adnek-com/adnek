package enrich

import (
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
