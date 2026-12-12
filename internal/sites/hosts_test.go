package sites

import (
	"errors"
	"slices"
	"testing"
)

func TestAllowsHost(t *testing.T) {
	p := Privacy{AllowedHosts: []string{"staging.example.net", "localhost"}}
	for _, tc := range []struct {
		domain, host string
		want         bool
	}{
		{"shop.de", "shop.de", true},
		{"shop.de", "SHOP.DE.", true},
		{"shop.de", "www.shop.de", true},
		{"shop.de", "evilshop.de", false},
		{"shop.de", "shop.de.evil.com", false},
		{"shop.de", "attacker.example", false},
		{"shop.de", "staging.example.net", true},
		{"shop.de", "a.staging.example.net", true},
		{"shop.de", "localhost", true}, // listed
		{"shop.de", "127.0.0.1", true},
		{"localhost", "127.0.0.1", true},
		{"localhost", "[::1]", true},
		{"", "anything.example", true},
		{"192.0.2.10", "192.0.2.10", true},
	} {
		if got := p.AllowsHost(tc.domain, tc.host); got != tc.want {
			t.Errorf("AllowsHost(%q, %q) = %v, want %v", tc.domain, tc.host, got, tc.want)
		}
	}
	// Loopback is not implicit: a site on a real domain does not accept localhost unless listed.
	if (Privacy{}).AllowsHost("shop.de", "localhost") || (Privacy{}).AllowsHost("shop.de", "127.0.0.1") {
		t.Error("localhost must not be allowed implicitly")
	}
}

func TestValidateAllowedHosts(t *testing.T) {
	p := DefaultPrivacy()
	p.AllowedHosts = []string{" https://Staging.Example.com/x ", "staging.example.com", "", "Bücher.de"}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.AllowedHosts, []string{"staging.example.com", "xn--bcher-kva.de"}) {
		t.Errorf("normalised = %v", p.AllowedHosts)
	}
	p.AllowedHosts = []string{"not a host!"}
	if err := p.Validate(); !errors.Is(err, ErrInvalidPrivacy) {
		t.Errorf("err = %v, want ErrInvalidPrivacy", err)
	}
}
