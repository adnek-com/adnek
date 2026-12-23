package sites

import (
	"strings"
	"testing"
)

func TestSnippet(t *testing.T) {
	priv := func(mode string) *Privacy {
		p := DefaultPrivacy()
		p.ConsentMode, p.AllowedHosts, p.CrossDomain = mode, []string{"shop.example.net"}, true
		return &p
	}
	site := Site{ID: 3, OrgID: 1, Domain: "www.example.com", Features: "behavior,performance,errors", CrossSite: true}
	shared := []string{"example.com", "example.org"} // cross-site visitors with consented ids
	for _, c := range []struct {
		name string
		s    Site
		org  []Site
		g    []string
		want string
	}{
		{"required", withPrivacy(site, priv(ConsentRequired)), nil, shared,
			`<script defer src="https://adnek.example.net/adnek.js" data-site="3" data-require-consent="true" data-vitals="true" data-errors="true" ` +
				`data-domains="example.com shop.example.net" data-cross-domain="example.com example.org shop.example.net www.example.com"></script>`},
		{"cookieless", withPrivacy(site, priv(ConsentCookieless)), nil, shared,
			`<script defer src="https://adnek.example.net/adnek.js" data-site="3" data-cookieless="true" data-vitals="true" data-errors="true" ` +
				`data-domains="example.com shop.example.net"></script>`},
		{"heatmaps, default sample", Site{ID: 3, Domain: "example.com", Features: "behavior,heatmaps"}, nil, nil,
			`<script defer src="https://adnek.example.net/adnek.js" data-site="3" data-heatmaps="10" data-domains="example.com"></script>`},
		{"heatmaps with consent (required)", withPrivacy(Site{ID: 3, Domain: "example.com", Features: "behavior,heatmaps", HeatmapSample: 25},
			priv(ConsentRequired)), nil, nil,
			`<script defer src="https://adnek.example.net/adnek.js" data-site="3" data-require-consent="true" data-heatmaps="25" ` +
				`data-heatmaps-consent="true" data-domains="example.com shop.example.net" data-cross-domain="example.com shop.example.net"></script>`},
		{"defaults, tracking host, sibling site", Site{ID: 5, OrgID: 1, Domain: "app.example.com", TrackingHost: "a.example.com", TrackingHostVerified: true},
			[]Site{{ID: 6, OrgID: 1, Domain: "www.example.com"}}, nil,
			`<script defer src="https://a.example.com/a.js" data-site="5" data-api="https://a.example.com/e" data-heartbeat="0" data-domains="app.example.com"></script>`},
	} {
		if got := Snippet("https://adnek.example.net/", c.s, c.org, c.g); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

func TestSnippetFormsMedia(t *testing.T) {
	s := Site{ID: 1, Domain: "example.com", Features: "behavior,forms,media"}
	if got := Snippet("", s, nil, nil); !strings.Contains(got, ` data-forms="true" data-media="true"`) {
		t.Errorf("forms and media: %s", got)
	}
}

func withPrivacy(s Site, p *Privacy) Site {
	s.Privacy = p
	return s
}

func TestSnippetCookieDomain(t *testing.T) {
	s := Site{ID: 1, Domain: "www.example.com", TrackingHost: "analytics.example.com", TrackingHostVerified: true, Features: "behavior"}
	if got := Snippet("", s, nil, nil); !strings.Contains(got, ` data-cookie-domain="example.com"`) {
		t.Errorf("own registrable domain with a tracking host: %s", got)
	}
	cookieless := s
	p := DefaultPrivacy()
	p.ConsentMode = ConsentCookieless
	cookieless.Privacy = &p
	for name, got := range map[string]string{
		"cookieless":       Snippet("", cookieless, nil, nil),
		"no tracking host": Snippet("https://adnek.example.net", Site{ID: 1, Domain: "example.com"}, nil, nil),
		"sibling website":  Snippet("", s, []Site{s, {ID: 2, Domain: "shop.example.com"}}, nil),
	} {
		if strings.Contains(got, "data-cookie-domain") {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestSnippetRecordings(t *testing.T) {
	p := DefaultPrivacy()
	p.RecordingSampleRate, p.RecordingUnmaskText = 25, true
	s := Site{ID: 1, Domain: "example.com", Features: "behavior,recordings", Privacy: &p}
	if got := Snippet("", s, nil, nil); !strings.Contains(got, ` data-recordings="25" data-recordings-text="true"`) {
		t.Errorf("recordings on: %s", got)
	}
	cnil := p
	cnil.ConsentMode = ConsentCookieless // consent is ignored: never recorded
	for name, s := range map[string]Site{
		"feature off": {ID: 1, Domain: "example.com", Features: "behavior", Privacy: &p},
		"cookieless":  {ID: 1, Domain: "example.com", Features: "behavior,recordings", Privacy: &cnil},
	} {
		if got := Snippet("", s, nil, nil); strings.Contains(got, "data-recordings") {
			t.Errorf("%s: %s", name, got)
		}
	}
}
