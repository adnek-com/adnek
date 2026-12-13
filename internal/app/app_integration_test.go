//go:build integration

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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

// TestEndToEnd sends two visits through collector -> embedded NATS -> worker -> ClickHouse
// and reads them back through the query, sites and me APIs.
func TestEndToEnd(t *testing.T) {
	ctx := t.Context()

	pgc, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("adnek"), tcpostgres.WithUsername("adnek"), tcpostgres.WithPassword("adnek"),
		tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, pgc)
	if err != nil {
		t.Fatal(err)
	}
	pgURL, err := pgc.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	// With the read-only user of deploy/compose: every query below reads through it, inserts and rollups do not.
	chc, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:25.8-alpine",
		tcclickhouse.WithDatabase("adnek"), tcclickhouse.WithUsername("adnek"), tcclickhouse.WithPassword("adnek"),
		testcontainers.WithEnv(map[string]string{"ADNEK_READER_PASSWORD": "reader"}),
		testcontainers.WithFiles(testcontainers.ContainerFile{HostFilePath: "../../deploy/compose/clickhouse-reader.xml",
			ContainerFilePath: "/etc/clickhouse-server/users.d/adnek-reader.xml", FileMode: 0o644}))
	testcontainers.CleanupContainer(t, chc)
	if err != nil {
		t.Fatal(err)
	}
	chURL, err := chc.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	readURL := strings.Replace(chURL, "//adnek:adnek@", "//adnek_reader:reader@", 1)
	if readURL == chURL {
		t.Fatalf("unexpected ClickHouse URL %s", chURL)
	}
	t.Setenv("ADNEK_CLICKHOUSE_READ_URL", readURL)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	base := "http://" + addr

	t.Setenv("ADNEK_ROLES", "all")
	t.Setenv("ADNEK_HTTP_ADDR", addr)
	t.Setenv("ADNEK_METRICS_ADDR", "127.0.0.1:0")
	t.Setenv("ADNEK_POSTGRES_URL", pgURL)
	t.Setenv("ADNEK_CLICKHOUSE_URL", chURL)
	t.Setenv("ADNEK_NATS_URL", "")
	t.Setenv("ADNEK_NATS_DATA_DIR", t.TempDir())
	t.Setenv("ADNEK_VALKEY_URL", "")
	t.Setenv("ADNEK_MIGRATE_ON_START", "false")
	t.Setenv("ADNEK_INGEST_FLUSH_INTERVAL", "200ms")
	t.Setenv("ADNEK_LOG_LEVEL", "warn")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}

	// The scaffold state: schema only, then a legacy adk_ token; Migrate below runs step M2, after
	// which the legacy token must keep working through its new legacy service account.
	if err := postgres.Migrate(ctx, pgURL); err != nil {
		t.Fatal(err)
	}
	sys := authz.System(ctx) // seeding and checks act as the operator (every org, row-level security)
	db, err := postgres.Open(ctx, pgURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	org, err := db.CreateOrg(sys, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	site, err := db.CreateSite(sys, org.ID, "Web", "example.com", "UTC", "")
	if err != nil {
		t.Fatal(err)
	}
	// T-02: a brand on several hosts. example.org (with its subdomains) also covers the allowed host shop.example.net and excludes the
	// payment provider; docs.example.org is another site of the org (own_websites).
	brand, err := db.CreateSite(sys, org.ID, "Brand", "example.org", "UTC", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateSite(sys, org.ID, "Docs", "docs.example.org", "UTC", ""); err != nil {
		t.Fatal(err)
	}
	bp := sites.DefaultPrivacy()
	bp.AllowedHosts, bp.ReferralExclusions = []string{"shop.example.net"}, []string{"checkout.stripe.com"}
	if _, err := db.UpdatePrivacy(sys, org.ID, brand.ID, bp); err != nil {
		t.Fatal(err)
	}
	token, _, err := db.CreateAPIToken(sys, org.ID, "e2e", []string{"read:stats"})
	if err != nil {
		t.Fatal(err)
	}
	ingestToken, _, err := db.CreateAPIToken(sys, org.ID, "logs", []string{"ingest"}) // ingest:write after M2
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	var owner *int64
	if err := db.Pool.QueryRow(sys, `SELECT service_account_id FROM api_tokens WHERE name = 'e2e'`).Scan(&owner); err != nil || owner == nil {
		t.Fatalf("legacy token not migrated to a service account: %v %v", owner, err)
	}

	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- Run(runCtx, cfg, "test") }()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("Run returned %v after shutdown", err)
		}
	})

	eventually(t, 30*time.Second, func() error {
		res, err := http.Get(base + "/readyz")
		if err != nil {
			return err
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("readyz %d", res.StatusCode)
		}
		return nil
	})

	// Two visits from different browsers (= different cookieless visitors):
	// A lands from Google on / and moves on to /pricing; B opens /docs directly and bounces.
	const (
		uaA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"
		uaB = "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:133.0) Gecko/20100101 Firefox/133.0"
	)
	send := func(ua, path, ref string) {
		t.Helper()
		ev := fmt.Sprintf(`{"site":%d,"type":"pageview","url":"https://example.com%s","ref":%q,"screen":"1920x1080","lang":"en"}`,
			site.ID, path, ref)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/event", bytes.NewBufferString(ev))
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("User-Agent", ua)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusAccepted {
			t.Fatalf("POST /api/event = %d, want 202", res.StatusCode)
		}
		time.Sleep(20 * time.Millisecond) // distinct timestamps, so the visit order is unambiguous
	}
	send(uaA, "/", "https://www.google.com/")
	send(uaA, "/pricing", "https://example.com/")
	send(uaB, "/docs", "")

	get := func(path string, out any) error {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		return do(req, out)
	}
	today := time.Now().UTC()
	query := func(body string) (result, error) {
		q := fmt.Sprintf(`{"site_ids":[%d],"from":%q,"to":%q,%s}`,
			site.ID, today.AddDate(0, 0, -1).Format(time.DateOnly), today.AddDate(0, 0, 1).Format(time.DateOnly), body)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/query", bytes.NewBufferString(q))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		var r result
		return r, do(req, &r)
	}

	// Channel is visit-level: the internal second pageview of A still counts as search.
	byChannel := `"metrics":["visitors","visits","pageviews"],"dimensions":["channel"],"sort":[{"field":"channel"}],"totals":true`
	eventually(t, 30*time.Second, func() error {
		r, err := query(byChannel)
		if err != nil {
			return err
		}
		if r.Totals["pageviews"] != 3.0 {
			return fmt.Errorf("totals = %v, want 3 pageviews", r.Totals)
		}
		return nil
	})
	r, err := query(byChannel)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := fmt.Sprint(r.Rows), "[[direct 1 1 1] [search 1 1 2]]"; got != want {
		t.Errorf("by channel rows = %s, want %s", got, want)
	}
	if got, want := fmt.Sprint(r.Totals), "map[pageviews:3 visitors:2 visits:2]"; got != want {
		t.Errorf("by channel totals = %s, want %s", got, want)
	}

	// Session mode: bounce rate and entry page.
	r, err = query(`"metrics":["visits","bounce_rate","avg_visit_duration"],"dimensions":["entry_page"],"sort":[{"field":"entry_page"}],"totals":true`)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Rows) != 2 || r.Rows[0][0] != "/" || r.Rows[0][2] != 0.0 || r.Rows[1][0] != "/docs" || r.Rows[1][2] != 100.0 {
		t.Errorf("by entry_page rows = %v, want / (bounce 0) and /docs (bounce 100)", r.Rows)
	}
	if r.Totals["visits"] != 2.0 || r.Totals["bounce_rate"] != 50.0 {
		t.Errorf("session totals = %v, want 2 visits, bounce_rate 50", r.Totals)
	}

	// Page-scoped: visitors per page never exceed pageviews.
	r, err = query(`"metrics":["visitors","pageviews"],"dimensions":["page"]`)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Rows) != 3 {
		t.Errorf("by page rows = %v, want 3 pages", r.Rows)
	}
	for _, row := range r.Rows {
		if v, pv := row[1].(float64), row[2].(float64); v > pv || v == 0 {
			t.Errorf("page %v: visitors %v, pageviews %v", row[0], v, pv)
		}
	}

	// Consent on the landing page (consent mode optional): C lands cookieless from a campaign, accepts the banner and
	// moves on with its new consent id. The collector passes the cookieless id along, so the worker continues the
	// visit: one visit with the campaign and two pageviews, not a campaign bounce plus a direct visit.
	const uaC = "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15"
	land := "https://example.com/?utm_source=news&utm_campaign=spring"
	for _, ev := range []string{
		fmt.Sprintf(`{"site":%d,"type":"pageview","url":%q}`, site.ID, land),
		fmt.Sprintf(`{"site":%d,"type":"pageview","url":"https://example.com/pricing","ref":%q,"consent":true,"vid":"00000000000000c8"}`, site.ID, land),
	} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/event", bytes.NewBufferString(ev))
		req.Header.Set("User-Agent", uaC)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		time.Sleep(20 * time.Millisecond)
	}
	byCampaign := `"metrics":["visits","pageviews"],"dimensions":["utm_campaign"],"filters":[{"dimension":"utm_campaign","op":"eq","values":["spring"]}]`
	eventually(t, 30*time.Second, func() error {
		r, err := query(byCampaign)
		if err != nil {
			return err
		}
		if got, want := fmt.Sprint(r.Rows), "[[spring 1 2]]"; got != want {
			return fmt.Errorf("by campaign rows = %s, want %s", got, want)
		}
		return nil
	})

	// T-02: sibling subdomains, allowed hosts and referral exclusions are no referrers; another org site is own_websites.
	const ua = "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15"
	for i, v := range [][2]string{
		{"https://app.example.org/", "https://www.example.org/pricing"},  // a sibling subdomain
		{"https://shop.example.net/", "https://checkout.stripe.com/pay"}, // referral exclusion, on the allowed host
		{"https://example.org/", "https://shop.example.net/cart"},        // allowed host
		{"https://example.org/start", "https://docs.example.org/guide"},  // another site of the org
	} {
		ev := fmt.Sprintf(`{"site":%d,"type":"pageview","url":%q,"ref":%q}`, brand.ID, v[0], v[1])
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/event?adnek_debug=1", bytes.NewBufferString(ev))
		req.Header.Set("User-Agent", fmt.Sprintf("%s v%d", ua, i)) // one cookieless visitor each
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusAccepted || res.Header.Get("X-Adnek-Drop") != "" {
			t.Fatalf("brand event %d: %d %q", i, res.StatusCode, res.Header.Get("X-Adnek-Drop"))
		}
	}
	brandQuery := func(body string) (result, error) {
		q := fmt.Sprintf(`{"site_ids":[%d],"from":%q,"to":%q,%s}`,
			brand.ID, today.AddDate(0, 0, -1).Format(time.DateOnly), today.AddDate(0, 0, 1).Format(time.DateOnly), body)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/query", bytes.NewBufferString(q))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		var r result
		return r, do(req, &r)
	}
	eventually(t, 30*time.Second, func() error {
		r, err := brandQuery(`"metrics":["visits"],"dimensions":["channel"],"sort":[{"field":"channel"}]`)
		if err != nil {
			return err
		}
		if got, want := fmt.Sprint(r.Rows), "[[direct 3] [own_websites 1]]"; got != want {
			return fmt.Errorf("brand channels = %s, want %s", got, want)
		}
		return nil
	})
	r, err = brandQuery(`"metrics":["visits"],"dimensions":["referrer_host"],"sort":[{"field":"referrer_host"}]`)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := fmt.Sprint(r.Rows), "[[ 3] [docs.example.org 1]]"; got != want {
		t.Errorf("brand referrers = %s, want %s (no self-referrals)", got, want)
	}

	var list struct {
		Sites []struct {
			ID           uint32     `json:"id"`
			All          bool       `json:"all"`
			Currency     string     `json:"currency"`
			FirstEventAt *time.Time `json:"first_event_at"`
			LastEventAt  *time.Time `json:"last_event_at"`
		} `json:"sites"`
	}
	if err := get("/api/v1/sites", &list); err != nil {
		t.Fatal(err)
	}
	for i, s := range list.Sites { // the automatic group (All websites and apps), there from two websites on
		if s.All {
			list.Sites = append(list.Sites[:i], list.Sites[i+1:]...)
			break
		}
	}
	if len(list.Sites) != 3 || list.Sites[0].ID != site.ID || list.Sites[0].Currency != "EUR" ||
		list.Sites[0].FirstEventAt == nil || list.Sites[0].LastEventAt == nil ||
		list.Sites[0].LastEventAt.Before(*list.Sites[0].FirstEventAt) {
		t.Errorf("sites = %+v, want site %d with currency EUR and first/last event times", list.Sites, site.ID)
	}

	var me struct {
		Org struct {
			ID   uint32 `json:"id"`
			Name string `json:"name"`
		} `json:"org"`
		TokenName string `json:"token_name"`
	}
	if err := get("/api/v1/me", &me); err != nil {
		t.Fatal(err)
	}
	if me.Org.ID != org.ID || me.Org.Name != "Acme" || me.TokenName != "e2e" {
		t.Errorf("me = %+v, want org %d Acme, token e2e", me, org.ID)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/sites", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Deprecation") != "true" || res.Header.Get("Sunset") == "" {
		t.Errorf("legacy token after M2: %d, Deprecation %q, Sunset %q", res.StatusCode, res.Header.Get("Deprecation"), res.Header.Get("Sunset"))
	}

	// Server log import (docs/tracking/server-logs.md): a person's pageview three days ago (past the 24 h limit of the
	// tracker path) and a GPTBot hit; importing the log twice stores both once.
	old := today.AddDate(0, 0, -3)
	stamp := old.Format("02/Jan/2006") + ":10:00:00 +0000"
	log := fmt.Sprintf("example.com:443 203.0.113.7 - - [%s] \"GET /imported HTTP/1.1\" 200 5 \"-\" \"%s\"\n"+
		"example.com:443 20.15.240.1 - - [%s] \"GET /imported HTTP/1.1\" 200 5 \"-\" \"GPTBot/1.2 (+https://openai.com/gptbot)\"\n",
		stamp, uaB, stamp)
	importLog := func(tok string) int {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/ingest/logs?format=vhost_combined", strings.NewReader(log))
		req.Header.Set("Authorization", "Bearer "+tok)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := importLog(token); code != http.StatusForbidden { // read:stats only
		t.Errorf("import with a stats token = %d, want 403", code)
	}
	for range 2 {
		if code := importLog(ingestToken); code != http.StatusOK {
			t.Fatalf("import = %d", code)
		}
	}
	day := old.Format(time.DateOnly)
	eventually(t, 30*time.Second, func() error {
		var bots struct{ Hits int }
		if err := get(fmt.Sprintf("/api/v1/sites/%d/bots?from=%s&to=%s", site.ID, day, day), &bots); err != nil {
			return err
		}
		q := fmt.Sprintf(`{"site_ids":[%d],"from":%q,"to":%q,"metrics":["pageviews"],"totals":true}`, site.ID, day, day)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/query", bytes.NewBufferString(q))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		var r result
		if err := do(req, &r); err != nil {
			return err
		}
		if bots.Hits != 1 || fmt.Sprint(r.Totals["pageviews"]) != "1" {
			return fmt.Errorf("imported: %d bot hits, %v pageviews; want 1 and 1", bots.Hits, r.Totals["pageviews"])
		}
		return nil
	})
}

type result struct {
	Rows   [][]any        `json:"rows"`
	Totals map[string]any `json:"totals"`
}

func do(req *http.Request, out any) error {
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s: status %d", req.Method, req.URL.Path, res.StatusCode)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func eventually(t *testing.T, timeout time.Duration, f func() error) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		err := f()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("condition not met within %s: %v", timeout, err)
		}
		time.Sleep(250 * time.Millisecond)
	}
}
