//go:build integration

package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// TestHostSeparation runs a full process (roles all) and an api,mcp,web process with ADNEK_STRICT_HOSTS on the same
// stores and checks every surface by host: the admin host serves all, a tracking host only the collector paths,
// strict mode drops events that bypass the tracking host, and the on-demand TLS ask endpoint (metrics port)
// answers 200 only for configured hosts (docs/tracking/multi-domain.md).
func TestHostSeparation(t *testing.T) {
	ctx := t.Context()
	pgc, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("adnek"), tcpostgres.WithUsername("adnek"), tcpostgres.WithPassword("adnek"),
		tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, pgc)
	if err != nil {
		t.Fatal(err)
	}
	pgURL, _ := pgc.ConnectionString(ctx, "sslmode=disable")
	chc, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:25.8-alpine",
		tcclickhouse.WithDatabase("adnek"), tcclickhouse.WithUsername("adnek"), tcclickhouse.WithPassword("adnek"))
	testcontainers.CleanupContainer(t, chc)
	if err != nil {
		t.Fatal(err)
	}
	chURL, _ := chc.ConnectionString(ctx)

	addrs := freeAddrs(t, 3)
	full, fullMetrics, split := addrs[0], addrs[1], addrs[2]
	t.Setenv("ADNEK_ROLES", "all")
	t.Setenv("ADNEK_HTTP_ADDR", full)
	t.Setenv("ADNEK_METRICS_ADDR", fullMetrics)
	t.Setenv("ADNEK_BASE_URL", "http://"+full)
	t.Setenv("ADNEK_ADMIN_HOSTS", "localhost")
	t.Setenv("ADNEK_POSTGRES_URL", pgURL)
	t.Setenv("ADNEK_CLICKHOUSE_URL", chURL)
	t.Setenv("ADNEK_NATS_URL", "")
	t.Setenv("ADNEK_NATS_DATA_DIR", t.TempDir())
	t.Setenv("ADNEK_LOG_LEVEL", "warn")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	sys := authz.System(ctx) // seeding and checks act as the operator (every org, row-level security)
	db, err := postgres.Open(ctx, pgURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	orgA, _ := db.CreateOrg(sys, "Org A")
	orgB, _ := db.CreateOrg(sys, "Org B")
	siteA, err := db.AddSite(sys, orgA.ID, sites.Site{Name: "Site A", Domain: "www.site-a.test", TrackingHost: "analytics.site-a.test", TrackingHostStrict: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RecordHostProof(sys, orgA.ID, "analytics.site-a.test", true); err != nil { // as if its DNS TXT record was found
		t.Fatal(err)
	}
	siteB, err := db.AddSite(sys, orgB.ID, sites.Site{Name: "Site B", Domain: "www.site-b.test"})
	if err != nil {
		t.Fatal(err)
	}

	splitCfg := cfg
	splitCfg.Roles, splitCfg.HTTPAddr, splitCfg.MetricsAddr, splitCfg.StrictHosts = []string{"api", "mcp", "web"}, split, "", true
	for _, c := range []config.Config{cfg, splitCfg} {
		runCtx, stop := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- Run(runCtx, c, "test") }()
		t.Cleanup(func() {
			stop()
			if err := <-done; err != nil {
				t.Errorf("Run(%v) returned %v", c.Roles, err)
			}
		})
		eventually(t, 30*time.Second, func() error {
			code, _, err := request(ctx, http.MethodGet, c.HTTPAddr, "localhost", "/readyz", "")
			if err == nil && code != http.StatusOK {
				err = fmt.Errorf("readyz %d", code)
			}
			return err
		})
	}

	ev := func(site uint32, host string) string {
		return fmt.Sprintf(`{"site":%d,"type":"pageview","url":"https://%s/"}`, site, host)
	}
	collector := map[string]bool{"/adnek.js": true, "/api/event": true, "/matomo.php": true, "/piwik.php": true, "/healthz": true, "/a.js": true, "/e": true}
	routes := []string{"/adnek.js", "/api/event", "/a.js", "/e", "/matomo.php", "/piwik.php", "/healthz", "/readyz", "/", "/settings/tracking",
		"/api/v1/me", "/api/v1/sites", "/mcp", "/.well-known/oauth-authorization-server", "/oauth/token", "/oauth/register"}
	for _, tc := range []struct {
		name, addr, host string
		served           func(path string) bool
	}{
		{"full, admin host", full, "127.0.0.1", func(string) bool { return true }},
		{"full, admin host from ADNEK_ADMIN_HOSTS", full, "localhost", func(string) bool { return true }},
		{"full, tracking host", full, "analytics.site-a.test", func(p string) bool { return collector[p] }},
		{"full, unknown host (not strict)", full, "www.site-a.test", func(string) bool { return true }},
		// The api pod has no collector routes: a tracking host gets nothing but /healthz there.
		// Collector files (paths with an extension) are 404 there; the rest falls back to the SPA.
		{"api, admin host", split, "localhost", func(p string) bool { return !strings.Contains(p, ".") || strings.HasPrefix(p, "/.well-known/") }},
		{"api, tracking host", split, "analytics.site-a.test", func(p string) bool { return p == "/healthz" }},
		{"api, unknown host (strict)", split, "www.site-a.test", func(string) bool { return false }},
	} {
		for _, path := range routes {
			method, body := http.MethodGet, ""
			if path == "/api/event" || path == "/e" {
				method, body = http.MethodPost, ev(siteA.ID, "www.site-a.test")
			}
			code, _, err := request(ctx, method, tc.addr, tc.host, path, body)
			if err != nil {
				t.Fatal(err)
			}
			if got := code != http.StatusNotFound; got != tc.served(path) {
				t.Errorf("%s: %s %s = %d", tc.name, method, path, code)
			}
		}
	}
	// /healthz on the tracking host echoes the instance id (the tracking host check relies on it).
	if _, hdr, _ := request(ctx, http.MethodGet, full, "analytics.site-a.test", "/healthz", ""); hdr.Get("adnek-Instance") != cfg.InstanceID() {
		t.Errorf("adnek-Instance = %q, want %q", hdr.Get("adnek-Instance"), cfg.InstanceID())
	}

	// Strict mode: the site A event above (via the tracking host) was accepted; via another host it is dropped.
	before := droppedTrackingHost(t, ctx, fullMetrics)
	for _, host := range []string{"127.0.0.1", "www.site-a.test"} {
		if code, _, _ := request(ctx, http.MethodPost, full, host, "/api/event", ev(siteA.ID, "www.site-a.test")); code != http.StatusAccepted {
			t.Errorf("event via %s = %d, want 202", host, code)
		}
	}
	// A non-strict site without a tracking host still accepts events via the admin host.
	if code, _, _ := request(ctx, http.MethodPost, full, "127.0.0.1", "/api/event", ev(siteB.ID, "www.site-b.test")); code != http.StatusAccepted {
		t.Errorf("site B event = %d", code)
	}
	if d := droppedTrackingHost(t, ctx, fullMetrics) - before; d != 2 {
		t.Errorf("tracking_host drops = %v, want 2", d)
	}

	// On-demand TLS ask (internal port only): admin and tracking hosts yes, anything else no. A host configured after
	// start (another process wrote it) is found by the rate-limited reload.
	siteB.TrackingHost = "analytics.site-b.test"
	if _, err := db.UpdateSite(sys, orgB.ID, siteB); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordHostProof(sys, orgB.ID, "analytics.site-b.test", true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2100 * time.Millisecond) // past sites.MissRefreshInterval of the misses above
	for host, want := range map[string]int{"127.0.0.1": 200, "localhost": 200, "analytics.site-a.test": 200, "analytics.site-b.test": 200,
		"www.site-a.test": 404, "evil.example": 404} {
		if code, _, _ := request(ctx, http.MethodGet, fullMetrics, "x", "/internal/tls-allowed?domain="+host, ""); code != want {
			t.Errorf("tls-allowed %s = %d, want %d", host, code, want)
		}
	}
	// On the public port /internal/ is a 404, never the ask endpoint (an empty 200).
	if code, _, _ := request(ctx, http.MethodGet, full, "127.0.0.1", "/internal/tls-allowed?domain=analytics.site-a.test", ""); code != http.StatusNotFound {
		t.Errorf("ask endpoint on the public port = %d, want 404", code)
	}
}

// freeAddrs returns n distinct free loopback addresses. All listeners stay open until every port is picked, so the
// kernel cannot hand the same port out twice (it did, and two servers of one test then fought over it).
func freeAddrs(t *testing.T, n int) []string {
	addrs := make([]string, n)
	for i := range addrs {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		addrs[i] = l.Addr().String()
	}
	return addrs
}

// request sends a request to addr with the given Host header.
func request(ctx context.Context, method, addr, host, path, body string) (int, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://"+addr+path, bytes.NewBufferString(body))
	if err != nil {
		return 0, nil, err
	}
	req.Host = host
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Firefox/133.0")
	if body != "" {
		req.Header.Set("Content-Type", "text/plain")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	return res.StatusCode, res.Header, nil
}

func droppedTrackingHost(t *testing.T, ctx context.Context, metrics string) float64 {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+metrics+"/metrics", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, `adnek_collector_dropped_total{reason="tracking_host",source="adnek"} `) {
			var v float64
			_, _ = fmt.Sscan(strings.Fields(line)[1], &v)
			return v
		}
	}
	return 0
}
