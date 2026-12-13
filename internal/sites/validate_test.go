package sites

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeDomain(t *testing.T) {
	ok := map[string]string{
		"example.com":                       "example.com",
		"  Shop.Example.COM  ":              "shop.example.com",
		"https://shop.example.com:8443/a?b": "shop.example.com",
		"http://example.com.":               "example.com",
		"bücher.de":                         "xn--bcher-kva.de",
		"https://BÜCHER.de/x":               "xn--bcher-kva.de",
		"localhost":                         "localhost",
		"192.0.2.10:8080":                   "192.0.2.10",
		"[2001:db8::1]":                     "2001:db8::1",
	}
	for in, want := range ok {
		if got, err := NormalizeDomain(in); err != nil || got != want {
			t.Errorf("NormalizeDomain(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	long := strings.Repeat(strings.Repeat("a", 60)+".", 5) + "com" // 308 characters
	for _, in := range []string{"", "   ", "https://", "exa mple.com", "user:pw@example.com", "-bad-.com", "a_b.com", long} {
		if got, err := NormalizeDomain(in); !errors.Is(err, ErrInvalidSite) {
			t.Errorf("NormalizeDomain(%q) = %q, %v; want ErrInvalidSite", in, got, err)
		}
	}
}

func TestSiteNormalize(t *testing.T) {
	s := Site{Name: "  Shop ", Domain: "HTTPS://Shop.example", Timezone: "", Currency: "usd"}
	if err := s.Normalize(); err != nil {
		t.Fatal(err)
	}
	if s.Name != "Shop" || s.Domain != "shop.example" || s.Timezone != "UTC" || s.Currency != "USD" {
		t.Errorf("normalized = %+v", s)
	}
	for _, bad := range []Site{
		{Name: "", Domain: "a.example"},
		{Name: strings.Repeat("x", MaxSiteName+1), Domain: "a.example"},
		{Name: "A", Domain: "a.example", Timezone: "Mars/Olympus"},
		{Name: "A", Domain: "a.example", Timezone: "Local"},
		{Name: "A", Domain: "a.example", Currency: "EURO"},
		{Name: "A", Domain: "a.example", Currency: "XXX"},
	} {
		if err := bad.Normalize(); !errors.Is(err, ErrInvalidSite) {
			t.Errorf("Normalize(%+v) = %v; want ErrInvalidSite", bad, err)
		}
	}
}

func TestTrackingHost(t *testing.T) {
	for _, tc := range []struct {
		domain, host, want string // want "" = invalid
	}{
		{"www.example.com", "analytics.example.com", "analytics.example.com"},
		{"www.example.com", "https://ANALYTICS.example.com./x", "analytics.example.com"},
		{"example.com", "example.com", "example.com"},
		{"www.example.com", "a.b.example.com", "a.b.example.com"},
		{"shop.co.uk", "adnek.shop.co.uk", "adnek.shop.co.uk"},
		{"bücher.de", "stats.bücher.de", "stats.xn--bcher-kva.de"},
		{"www.example.com", "analytics.example.org", ""}, // another registrable domain
		{"www.example.com", "example.com.evil.com", ""},  // suffix trick
		{"www.example.com", "evilexample.com", ""},       // label boundary
		{"www.example.com", "com", ""},                   // public suffix
		{"shop.co.uk", "other.co.uk", ""},                // sibling under a multi-label suffix
		{"foo.github.io", "adnek.bar.github.io", ""},     // private suffix (PSL): another owner
		{"foo.github.io", "adnek.foo.github.io", "adnek.foo.github.io"},
		{"www.example.com", "192.0.2.1", ""},
		{"localhost", "adnek.localhost", ""},
		{"192.0.2.1", "adnek.example.com", ""},
		{"www.example.com", "not a host", ""},
	} {
		s := Site{Name: "x", Domain: tc.domain, TrackingHost: tc.host, TrackingHostStrict: true}
		err := s.Normalize()
		if tc.want == "" {
			if !errors.Is(err, ErrInvalidSite) {
				t.Errorf("%s / %s: err = %v, want ErrInvalidSite", tc.domain, tc.host, err)
			}
			continue
		}
		if err != nil || s.TrackingHost != tc.want || !s.TrackingHostStrict {
			t.Errorf("%s / %s = %q strict %v, %v; want %q", tc.domain, tc.host, s.TrackingHost, s.TrackingHostStrict, err, tc.want)
		}
	}
	// Clearing the host turns strict mode off.
	s := Site{Name: "x", Domain: "example.com", TrackingHost: "  ", TrackingHostStrict: true}
	if err := s.Normalize(); err != nil || s.TrackingHost != "" || s.TrackingHostStrict {
		t.Errorf("cleared = %+v, %v", s, err)
	}
}

func TestAppSiteDomain(t *testing.T) {
	for in, want := range map[string]string{"com.example.shop": "com.example.shop", "Com.Example.My_App": "com.example.my_app"} {
		s := Site{Name: "App", Domain: in, Kind: KindApp}
		if err := s.Normalize(); err != nil || s.Domain != want {
			t.Errorf("app domain %q = %q, %v; want %q", in, s.Domain, err, want)
		}
	}
	if err := (&Site{Name: "Web", Domain: "a_b.example"}).Normalize(); !errors.Is(err, ErrInvalidSite) {
		t.Errorf("website with underscore domain: %v", err)
	}
	s := Site{Kind: KindApp}
	if err := s.ApplyPreset(""); err != nil || !s.HasFeature(FeatureApp) || s.HasFeature(FeatureEcommerce) {
		t.Errorf("app features: %v %v", s.FeatureList(), err)
	}
	p := DefaultPrivacy()
	p.AllowedHosts = []string{"com.example.my_app"}
	if err := p.Validate(); err != nil || p.AllowedHosts[0] != "com.example.my_app" {
		t.Errorf("app id as allowed host: %v %v", p.AllowedHosts, err)
	}
}
