package api

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

func newTrackingAPI(t *testing.T, probe *HostProbe) (humatest.TestAPI, *memSites) {
	store := newMemSites(
		sites.Site{ID: 1, OrgID: 1, Name: "Site A", Domain: "www.example.org", Timezone: "UTC", Currency: "EUR"},
		sites.Site{ID: 2, OrgID: 1, Name: "Shop", Domain: "shop.example.org", Timezone: "UTC", Currency: "EUR"},
		sites.Site{ID: 3, OrgID: 2, Name: "Squatter", Domain: "blog.example.org", Timezone: "UTC", Currency: "EUR"},
		sites.Site{ID: 4, OrgID: 1, Name: "Example", Domain: "www.example.com", Timezone: "UTC", Currency: "EUR"},
	)
	verifier := principals{"admin1": tokenUser(1, authz.RoleAdmin), "admin2": tokenUser(2, authz.RoleAdmin),
		"analyst1": tokenUser(1, authz.RoleAnalyst)}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{
		Sites: store, SiteWriter: store, Auth: auth.New(verifier, nil), BaseURL: "https://analytics.example.net",
		AdminHosts: []string{"analytics.example.net", "adnek.example.org"}, InstanceID: "0123456789abcdef", InstanceProbeKey: []byte("probe key"),
		PublicIPs: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, HostProbe: probe, HostProofs: store, Version: "test",
	}))
	return api, store
}

func TestTrackingHostWrites(t *testing.T) {
	api, store := newTrackingAPI(t, nil)
	for name, tt := range map[string]struct {
		path, auth string
		body       map[string]any
		want       int
	}{
		"other registrable domain": {"/api/v1/sites/1", bearer("admin1"), map[string]any{"tracking_host": "analytics.example.com"}, 422},
		"admin host":               {"/api/v1/sites/1", bearer("admin1"), map[string]any{"tracking_host": "ADNEK.example.org"}, 422},
		"strict without host":      {"/api/v1/sites/1", bearer("admin1"), map[string]any{"tracking_host_strict": true}, 422},
		"ip":                       {"/api/v1/sites/1", bearer("admin1"), map[string]any{"tracking_host": "192.0.2.1"}, 422},
		"analyst":                  {"/api/v1/sites/1", bearer("analyst1"), map[string]any{"tracking_host": "t.example.org"}, 403},
	} {
		t.Run(name, func(t *testing.T) {
			if resp := api.Patch(tt.path, tt.auth, tt.body); resp.Code != tt.want {
				t.Errorf("status = %d, want %d: %s", resp.Code, tt.want, resp.Body)
			}
		})
	}
	resp := api.Patch("/api/v1/sites/1", bearer("admin1"), map[string]any{"tracking_host": "https://T.example.org/", "tracking_host_strict": true})
	if resp.Code != 200 || !strings.Contains(resp.Body.String(), `"tracking_host":"t.example.org"`) || !strings.Contains(resp.Body.String(), `"tracking_host_strict":true`) {
		t.Fatalf("set = %d: %s", resp.Code, resp.Body)
	}
	// Another site of the same org may share the host, and so may another org: a pending claim blocks nobody
	// (GAP-1; the first org that verifies owns the host, TestVerifyTrackingHost).
	if resp := api.Patch("/api/v1/sites/2", bearer("admin1"), map[string]any{"tracking_host": "t.example.org"}); resp.Code != 200 {
		t.Errorf("same org = %d: %s", resp.Code, resp.Body)
	}
	if resp := api.Patch("/api/v1/sites/3", bearer("admin2"), map[string]any{"tracking_host": "t.example.org"}); resp.Code != 200 {
		t.Errorf("other org = %d: %s", resp.Code, resp.Body)
	}
	// Clearing the host turns strict mode off.
	resp = api.Patch("/api/v1/sites/1", bearer("admin1"), map[string]any{"tracking_host": ""})
	if resp.Code != 200 || store.m[1].TrackingHost != "" || store.m[1].TrackingHostStrict {
		t.Errorf("clear = %d %+v: %s", resp.Code, store.m[1], resp.Body)
	}
	// createSite takes the host; while it is pending the snippet loads from the adnek host.
	resp = api.Post("/api/v1/sites", bearer("admin1"), map[string]any{"name": "New", "domain": "new.example.org", "timezone": "UTC",
		"currency": "EUR", "tracking_host": "t.example.org"})
	if resp.Code != 201 || !strings.Contains(resp.Body.String(), `"tracking_host_verified":false`) ||
		!strings.Contains(resp.Body.String(), `src=\"https://analytics.example.net/adnek.js\"`) {
		t.Errorf("create = %d: %s", resp.Code, resp.Body)
	}
	if resp := api.Post("/api/v1/sites", bearer("admin1"), map[string]any{"name": "Bad", "domain": "x.example.org", "timezone": "UTC",
		"currency": "EUR", "tracking_host": "analytics.example.net"}); resp.Code != 422 {
		t.Errorf("create with admin host = %d", resp.Code)
	}
}

// txtRecords is a DNS stand-in for verifyTrackingHost: the TXT values by record name.
func txtRecords(m map[string][]string) *HostProbe {
	return &HostProbe{LookupTXT: func(_ context.Context, name string) ([]string, error) {
		if v, ok := m[name]; ok {
			return v, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}}
}

func TestTrackingSetup(t *testing.T) {
	api, _ := newTrackingAPI(t, txtRecords(map[string][]string{"_adnek-challenge.t.example.org": {"adnek-verification=tok-1"}}))
	var got TrackingSetup
	resp := api.Get("/api/v1/sites/1/tracking-host", bearer("analyst1"))
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil || resp.Code != 200 {
		t.Fatalf("%d %v: %s", resp.Code, err, resp.Body)
	}
	if got.AdminHost != "analytics.example.net" || len(got.PublicIPs) != 1 || got.PublicIPs[0] != "127.0.0.1" ||
		!strings.Contains(got.Snippet, "https://analytics.example.net/adnek.js") {
		t.Errorf("no host: %+v", got)
	}
	api.Patch("/api/v1/sites/1", bearer("admin1"), map[string]any{"tracking_host": "t.example.org"})
	resp = api.Get("/api/v1/sites/1/tracking-host", bearer("analyst1"))
	_ = json.Unmarshal(resp.Body.Bytes(), &got)
	if got.TrackingHost != "t.example.org" || got.TrackingHostVerified || got.RecordName != "_adnek-challenge.t.example.org" ||
		got.RecordValue != "adnek-verification=tok-1" || !strings.Contains(got.Snippet, "https://analytics.example.net/adnek.js") {
		t.Errorf("pending host: %+v", got)
	}
	if resp := api.Post("/api/v1/sites/1/tracking-host/verify", bearer("admin1")); resp.Code != 200 {
		t.Fatalf("verify = %d: %s", resp.Code, resp.Body)
	}
	resp = api.Get("/api/v1/sites/1/tracking-host", bearer("analyst1"))
	_ = json.Unmarshal(resp.Body.Bytes(), &got)
	if !got.TrackingHostVerified || got.CSP != "script-src https://t.example.org; connect-src https://t.example.org" ||
		got.Snippet != `<script defer src="https://t.example.org/a.js" data-site="1" data-api="https://t.example.org/e" data-domains="example.org"></script>` { // shop.example.org is another website: no shared cookie domain
		t.Errorf("with host: %+v", got)
	}
	if resp := api.Get("/api/v1/sites/3/tracking-host", bearer("admin1")); resp.Code != 404 {
		t.Errorf("foreign site = %d", resp.Code)
	}
}

// GAP-1: two orgs claim the same host; neither blocks the other until one proves it by DNS TXT, then the other's
// verification is refused (409), even with its own record published.
func TestVerifyTrackingHost(t *testing.T) {
	records := map[string][]string{}
	api, store := newTrackingAPI(t, txtRecords(records))
	for id, tok := range map[string]string{"1": "admin1", "3": "admin2"} {
		if resp := api.Patch("/api/v1/sites/"+id, bearer(tok), map[string]any{"tracking_host": "t.example.org"}); resp.Code != 200 {
			t.Fatalf("claim %s = %d: %s", id, resp.Code, resp.Body)
		}
	}
	if resp := api.Post("/api/v1/sites/3/tracking-host/verify", bearer("admin2")); resp.Code != 422 ||
		!strings.Contains(resp.Body.String(), "_adnek-challenge.t.example.org") {
		t.Errorf("no record = %d: %s", resp.Code, resp.Body)
	}
	if resp := api.Post("/api/v1/sites/1/tracking-host/verify", bearer("analyst1")); resp.Code != 403 {
		t.Errorf("analyst = %d", resp.Code)
	}
	if resp := api.Post("/api/v1/sites/3/tracking-host/verify", bearer("admin1")); resp.Code != 404 {
		t.Errorf("foreign site = %d", resp.Code)
	}
	records["_adnek-challenge.t.example.org"] = []string{"other", "adnek-verification=tok-2", "adnek-verification=tok-1"}
	if resp := api.Post("/api/v1/sites/3/tracking-host/verify", bearer("admin2")); resp.Code != 200 || !store.m[3].TrackingHostVerified {
		t.Fatalf("first verifier = %d: %s", resp.Code, resp.Body)
	}
	if resp := api.Post("/api/v1/sites/1/tracking-host/verify", bearer("admin1")); resp.Code != 409 || store.m[1].TrackingHostVerified {
		t.Errorf("second verifier = %d: %s", resp.Code, resp.Body)
	}
	if resp := api.Post("/api/v1/sites/2/tracking-host/verify", bearer("admin1")); resp.Code != 422 {
		t.Errorf("no host = %d", resp.Code)
	}
}

// Verify is rate-limited per org (each call is a DNS query for a name the caller chose); a claim that is already
// verified flags a still pending site without a lookup; a freed host (no claim) reads as pending, not as an error.
func TestVerifyTrackingHostLimits(t *testing.T) {
	lookups := 0
	api, store := newTrackingAPI(t, &HostProbe{LookupTXT: func(_ context.Context, name string) ([]string, error) {
		lookups++
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}})
	api.Patch("/api/v1/sites/1", bearer("admin1"), map[string]any{"tracking_host": "t.example.org"})
	for i := range verifyPerMinute {
		if resp := api.Post("/api/v1/sites/1/tracking-host/verify", bearer("admin1")); resp.Code != 422 {
			t.Fatalf("lookup %d = %d: %s", i, resp.Code, resp.Body)
		}
	}
	resp := api.Post("/api/v1/sites/1/tracking-host/verify", bearer("admin1"))
	if resp.Code != 429 || resp.Header().Get("Retry-After") == "" || lookups != verifyPerMinute {
		t.Errorf("over the limit = %d (Retry-After %q, %d lookups)", resp.Code, resp.Header().Get("Retry-After"), lookups)
	}

	store.mu.Lock()
	store.verified = map[string]uint32{"t.example.org": 1} // claim verified, site 1 still pending (the race of 00138)
	store.mu.Unlock()
	if resp := api.Post("/api/v1/sites/1/tracking-host/verify", bearer("admin1")); resp.Code != 200 || !store.m[1].TrackingHostVerified || lookups != verifyPerMinute {
		t.Errorf("verified claim = %d, site %+v, %d lookups: %s", resp.Code, store.m[1], lookups, resp.Body)
	}

	store.mu.Lock()
	store.noClaim = true
	s := store.m[1]
	s.TrackingHostVerified = false
	store.m[1] = s
	store.mu.Unlock()
	var got TrackingSetup
	resp = api.Get("/api/v1/sites/1/tracking-host", bearer("analyst1"))
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil || resp.Code != 200 || got.TrackingHostVerified || got.RecordName != "" {
		t.Errorf("freed host = %d %+v: %s", resp.Code, got, resp.Body)
	}
}

// The check against a local TLS server standing in for https://example.com (the httptest certificate's name).
func TestCheckTrackingHost(t *testing.T) {
	instance, hits := "0123456789abcdef", 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		switch {
		case r.URL.Path == "/healthz" && r.Host == "example.com" && instance != "redirect":
			if instance != "" && auth.ValidInstanceProbe([]byte("probe key"), r.Header.Get(auth.ProbeHeader), time.Now()) { // signed by the check (EDGE-8)
				w.Header().Set("adnek-Instance", instance)
			}
		case r.URL.Path == "/healthz" && instance == "redirect":
			http.Redirect(w, r, "https://example.com/elsewhere", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	addr, cname := netip.MustParseAddr("127.0.0.1"), "example.com"
	var lookupErr error
	probe := &HostProbe{Port: u.Port(), RootCAs: pool, AllowPrivate: true,
		LookupIP: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{addr}, lookupErr
		},
		LookupCNAME: func(context.Context, string) (string, error) { return cname + ".", nil },
	}
	api, _ := newTrackingAPI(t, probe)
	check := func() TrackingHostCheck {
		t.Helper()
		resp := api.Post("/api/v1/sites/4/tracking-host/check", bearer("admin1"))
		var c TrackingHostCheck
		if err := json.Unmarshal(resp.Body.Bytes(), &c); err != nil || resp.Code != 200 {
			t.Fatalf("check = %d %v: %s", resp.Code, err, resp.Body)
		}
		return c
	}
	if resp := api.Post("/api/v1/sites/4/tracking-host/check", bearer("admin1")); resp.Code != 422 {
		t.Errorf("without host = %d", resp.Code)
	}
	api.Patch("/api/v1/sites/4", bearer("admin1"), map[string]any{"tracking_host": "example.com"})
	if resp := api.Post("/api/v1/sites/4/tracking-host/check", bearer("analyst1")); resp.Code != 403 {
		t.Errorf("analyst = %d", resp.Code)
	}

	if c := check(); !c.OK || !c.DNS.OK || !c.TLS.OK || !c.Instance.OK || c.Addresses[0] != "127.0.0.1" || c.CNAME != "" {
		t.Errorf("all good: %+v", c)
	}
	instance = "fedcba9876543210"
	if c := check(); c.OK || !c.TLS.OK || c.Instance.OK || !strings.Contains(c.Instance.Message, "different adnek instance") {
		t.Errorf("other instance: %+v", c)
	}
	instance = ""
	if c := check(); c.OK || c.Instance.OK || !strings.Contains(c.Instance.Message, "not routed to adnek") {
		t.Errorf("no header: %+v", c)
	}
	instance, hits = "redirect", 0
	if c := check(); c.Instance.OK || !strings.Contains(c.Instance.Message, "redirects") || hits != 1 {
		t.Errorf("redirect (followed: %d requests): %+v", hits, c)
	}
	instance = "0123456789abcdef"
	probe.RootCAs = x509.NewCertPool() // certificate not trusted
	if c := check(); c.OK || c.TLS.OK || !strings.Contains(c.TLS.Message, "certificate") {
		t.Errorf("bad certificate: %+v", c)
	}
	probe.RootCAs = pool
	cname = "customer.tracking-vendor.example"
	if c := check(); c.OK || c.DNS.OK || !strings.Contains(c.DNS.Message, "third-party") || c.CNAME != cname {
		t.Errorf("third-party CNAME: %+v", c)
	}
	cname = "analytics.example.net" // this instance's admin host: allowed with a hint
	if c := check(); !c.OK || !strings.Contains(c.DNS.Message, "this instance") {
		t.Errorf("CNAME to the instance: %+v", c)
	}
	cname = "example.com"
	addr = netip.MustParseAddr("127.0.0.2") // not ADNEK_PUBLIC_IPS
	if c := check(); c.OK || c.DNS.OK || !strings.Contains(c.DNS.Message, "this instance is at 127.0.0.1") {
		t.Errorf("wrong address: %+v", c)
	}
	addr = netip.MustParseAddr("127.0.0.1")
	lookupErr = errors.New("no such host")
	if c := check(); c.OK || c.DNS.OK || c.TLS.OK || !strings.Contains(c.DNS.Message, "no A or AAAA record") {
		t.Errorf("no DNS: %+v", c)
	}
	lookupErr = nil
	// SSRF guard: without AllowPrivate a loopback/private target is never contacted.
	probe.AllowPrivate, hits = false, 0
	if c := check(); c.OK || c.TLS.OK || hits != 0 || !strings.Contains(c.TLS.Message, "non-public address") {
		t.Errorf("private address contacted (%d requests): %+v", hits, c)
	}
}

func TestPublicAddr(t *testing.T) {
	for a, want := range map[string]bool{"8.8.8.8": true, "2a00:1450::1": true, "127.0.0.1": false, "10.1.2.3": false,
		"192.168.1.1": false, "172.16.0.1": false, "169.254.169.254": false, "100.64.0.1": false, "0.0.0.0": false,
		"::1": false, "fd00::1": false, "fe80::1": false, "224.0.0.1": false,
		// SEC-10: ranges the old filter missed (NAT64 / 6to4 can map to internal IPv4).
		"0.1.2.3": false, "192.0.0.8": false, "198.18.0.1": false, "64:ff9b::a00:1": false, "2002:a00:1::1": false} {
		if got := publicAddr(netip.MustParseAddr(a)); got != want {
			t.Errorf("publicAddr(%s) = %v", a, got)
		}
	}
}
