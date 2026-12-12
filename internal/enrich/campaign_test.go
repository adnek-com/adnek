package enrich

import (
	"testing"

	"github.com/adnek-com/adnek/internal/event"
)

func TestCampaignParams(t *testing.T) {
	e, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for _, tc := range []struct {
		name, query, rcn, rck string
		want                  [5]string // source, medium, campaign, term, content
		channel               string
	}{
		{"utm", "utm_source=nl&utm_medium=email&utm_campaign=jan&utm_term=t&utm_content=c", "", "", [5]string{"nl", "email", "jan", "t", "c"}, ChannelEmail},
		{"mtm", "mtm_source=nl&mtm_medium=cpc&mtm_campaign=jan&mtm_keyword=k&mtm_content=c", "", "", [5]string{"nl", "cpc", "jan", "k", "c"}, ChannelCampaign},
		{"pk legacy", "pk_campaign=jan&pk_kwd=k&pk_source=nl&pk_medium=cpc", "", "", [5]string{"nl", "cpc", "jan", "k", ""}, ChannelCampaign},
		{"utm beats mtm beats pk", "pk_campaign=p&mtm_campaign=m&utm_campaign=u&pk_source=ps&mtm_source=ms", "", "", [5]string{"ms", "", "u", "", ""}, ChannelCampaign},
		{"per field", "utm_source=nl&mtm_campaign=spring", "", "", [5]string{"nl", "", "spring", "", ""}, ChannelCampaign},
		{"campaign id names the campaign", "mtm_cid=42", "", "", [5]string{"", "", "42", "", ""}, ChannelCampaign},
		{"name beats id", "mtm_cid=42&pk_campaign=jan", "", "", [5]string{"", "", "jan", "", ""}, ChannelCampaign},
		{"blank ignored", "utm_campaign=+&mtm_campaign=jan", "", "", [5]string{"", "", "jan", "", ""}, ChannelCampaign},
		{"matomo attribution", "x=1", "Spring", "shoes", [5]string{"", "", "Spring", "shoes", ""}, ChannelCampaign},
		{"url params beat attribution", "mtm_source=nl", "Spring", "shoes", [5]string{"nl", "", "", "", ""}, ChannelCampaign},
		{"none", "x=1", "", "", [5]string{}, ChannelDirect},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev := e.Enrich(event.Raw{URL: "https://shop.de/?" + tc.query, Campaign: tc.rcn, CampaignKeyword: tc.rck})
			got := [5]string{ev.UTMSource, ev.UTMMedium, ev.UTMCampaign, ev.UTMTerm, ev.UTMContent}
			if got != tc.want || ev.Channel != tc.channel {
				t.Errorf("got %q channel %s, want %q channel %s", got, ev.Channel, tc.want, tc.channel)
			}
		})
	}
}
