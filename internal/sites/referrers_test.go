package sites

import (
	"context"
	"log/slog"
	"testing"
	"time"
)

func TestInternalReferrer(t *testing.T) {
	site := Site{ID: 1, OrgID: 7, Domain: "example.com", Privacy: &Privacy{
		AllowedHosts: []string{"shop.example.net"}, ReferralExclusions: []string{"checkout.stripe.com"}}}
	blog := Site{ID: 2, OrgID: 7, Domain: "blog.example.com"}
	other := Site{ID: 3, OrgID: 7, Domain: "partner.org"}
	org := []Site{site, blog, other}
	for _, c := range []struct {
		ref  string
		want bool
	}{
		{"www.example.com", true},     // sibling of app.example.com: the review's self-referral
		{"timer.example.com", true},   // under the site domain
		{"shop.example.net", true},    // allowed host
		{"eu.shop.example.net", true}, // and its subdomains
		{"checkout.stripe.com", true}, // referral exclusion
		{"pay.checkout.stripe.com", true},
		{"blog.example.com", false},    // another site of the org: own_websites
		{"a.blog.example.com", false},  // most specific host wins
		{"partner.org", false},         // another site of the org
		{"www.google.com", false},      // a real referrer
		{"example.com.evil.io", false}, // not under the domain
		{"stripe.com", false},
		{"", false},
	} {
		if got := InternalReferrer(site, org, c.ref); got != c.want {
			t.Errorf("InternalReferrer(%q) = %v, want %v", c.ref, got, c.want)
		}
	}

	// A site on a subdomain counts its registrable domain as its own, unless another site claims the host.
	app := Site{ID: 4, OrgID: 8, Domain: "app.example.de"}
	www := Site{ID: 5, OrgID: 8, Domain: "www.example.de"} // www is ignored: it claims example.de and all below
	if !InternalReferrer(app, []Site{app}, "www.example.de") {
		t.Error("www.example.de should be internal to app.example.de without other sites")
	}
	if InternalReferrer(app, []Site{app, www}, "www.example.de") || InternalReferrer(app, []Site{app, www}, "timer.example.de") {
		t.Error("hosts of www.example.de's site should stay referrals of app.example.de (own_websites)")
	}
	if !InternalReferrer(app, []Site{app, www}, "eu.app.example.de") {
		t.Error("app's own subdomain should be internal")
	}
	// No registrable domain (localhost, IP addresses): only exact hosts.
	local := Site{ID: 6, Domain: "localhost"}
	if !InternalReferrer(local, nil, "localhost") || InternalReferrer(local, nil, "127.0.0.1") {
		t.Error("localhost site")
	}
}

func TestRegistryInternalReferrer(t *testing.T) {
	r := NewRegistry(func(_ context.Context) ([]Site, error) {
		return []Site{{ID: 1, OrgID: 7, Domain: "example.com"}, {ID: 2, OrgID: 7, Domain: "blog.example.com"}}, nil
	}, time.Minute, slog.Default())
	if err := r.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if in, known := r.InternalReferrer(7, 1, "app.example.com"); !in || !known {
		t.Errorf("app.example.com = %v %v, want internal", in, known)
	}
	if in, known := r.InternalReferrer(7, 1, "blog.example.com"); in || !known {
		t.Errorf("blog.example.com = %v %v, want a referral", in, known)
	}
	if _, known := r.InternalReferrer(8, 1, "app.example.com"); known {
		t.Error("a site of another org must be unknown")
	}
	if _, known := r.InternalReferrer(7, 99, "app.example.com"); known {
		t.Error("an unknown site must be unknown")
	}
}
