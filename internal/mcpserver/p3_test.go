package mcpserver

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/sites"
)

// URL rules of the url_rules cases.
var (
	wid   = sites.URLRule{Pattern: `^/workouts/\d+`, Replacement: "/workouts/:id"}
	uname = sites.URLRule{Pattern: `^/u/[^/]+`, Replacement: "/u/:name"}
)

// privacyCases are, per privacyView field, a change from before to after and what it does (concept §9 and §12: tighten
// T1, tighten by dropping events T2, shorten retention T2, loosen only in the web UI). Every field needs a rule
// (privacyRules) and cases here.
var privacyCases = map[string][]struct {
	before, after any
	want          effect
}{
	"retention_months":      {{25, 13, shortens}, {0, 37, shortens}, {13, 25, loosens}, {13, 0, loosens}, {13, 13, unchanged}},
	"respect_dnt":           {{false, true, drops}, {true, false, loosens}},
	"store_ip_none":         {{false, true, tightens}, {true, false, loosens}},
	"excluded_ips":          {{[]string{"10.0.0.0/8"}, []string{"10.0.0.0/8", "1.2.3.4/32"}, drops}, {[]string{"10.0.0.0/8"}, []string{}, loosens}},
	"excluded_user_agents":  {{[]string{}, []string{"bot"}, drops}, {[]string{"bot"}, []string{"crawler"}, loosens}},
	"excluded_query_params": {{[]string{"Email"}, []string{"email", "token"}, tightens}, {[]string{"email"}, []string{}, loosens}},
	"referral_exclusions":   {{[]string{}, []string{"checkout.stripe.com"}, tightens}, {[]string{"pay.example"}, []string{}, loosens}},
	"url_rules": {
		{[]sites.URLRule{}, []sites.URLRule{wid}, tightens},
		{[]sites.URLRule{wid}, []sites.URLRule{wid, uname}, tightens}, // appended
		{[]sites.URLRule{wid}, []sites.URLRule{uname, wid}, loosens},  // inserted before: wid may stop matching
		{[]sites.URLRule{wid, uname}, []sites.URLRule{uname, wid}, loosens},
		{[]sites.URLRule{wid}, []sites.URLRule{{Pattern: wid.Pattern, Replacement: "/w/$0"}}, loosens},
		{[]sites.URLRule{wid}, []sites.URLRule{}, loosens},
		{[]sites.URLRule{wid}, []sites.URLRule{wid}, unchanged},
	},
	"allowed_hosts": {{[]string{"staging.example"}, []string{}, drops}, {[]string{}, []string{"evil.example"}, loosens}},
	"consent_mode": {{"optional", "required", drops}, {"cookieless", "required", drops}, {"optional", "cookieless", tightens},
		{"required", "optional", loosens}, {"cookieless", "optional", loosens}, {"required", "cookieless", loosens}},
	"location_detail":       {{"city", "region", tightens}, {"region", "country", tightens}, {"country", "city", loosens}},
	"cross_domain_linking":  {{true, false, tightens}, {false, true, loosens}},
	"user_id_enabled":       {{true, false, tightens}, {false, true, loosens}},
	"accept_without_key":    {{true, false, drops}, {false, true, loosens}},
	"recording_sample_rate": {{0, 5, tightens}, {20, 10, tightens}, {0, 20, loosens}, {10, 0, unchanged}},
	"recording_unmask_text": {{true, false, tightens}, {false, true, loosens}},
	"visitor_log_enabled":   {{true, false, tightens}, {false, true, loosens}},
	"cross_site":            {{true, false, tightens}, {false, true, loosens}},
}

// TestPrivacyRules: every privacy setting update_privacy can change is classified, in both directions; a new field of
// sites.Privacy (or of privacyView) without a rule and cases fails here, so it cannot be loosened over MCP unnoticed.
func TestPrivacyRules(t *testing.T) {
	var fields []string
	var walk func(reflect.Type)
	walk = func(rt reflect.Type) {
		for i := range rt.NumField() {
			f := rt.Field(i)
			if f.Anonymous {
				walk(f.Type)
				continue
			}
			if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" && name != "-" && !slices.Contains(privacyReadOnly, name) {
				fields = append(fields, name)
			}
		}
	}
	walk(reflect.TypeFor[privacyView]())
	for _, name := range fields {
		if privacyRules[name] == nil || len(privacyCases[name]) == 0 {
			t.Errorf("privacy field %s has no rule or no cases: classify it (tighten, shorten or loosen) in privacytools.go", name)
		}
		var dirs []effect
		for _, c := range privacyCases[name] {
			if got := privacyRules[name](c.before, c.after); got != c.want {
				t.Errorf("%s %v -> %v = %d, want %d", name, c.before, c.after, got, c.want)
			}
			dirs = append(dirs, c.want)
		}
		if privacyRules[name] != nil && !slices.Contains(dirs, loosens) {
			t.Errorf("%s: no case that loosens", name)
		}
	}
	if len(privacyRules) != len(fields) {
		t.Errorf("%d rules for %d fields: a rule names no field", len(privacyRules), len(fields))
	}
	// The input of update_privacy offers exactly the classified fields.
	for _, name := range argNames(reflect.TypeFor[UpdatePrivacyInput]()) {
		if !slices.Contains(fields, name) && !slices.Contains([]string{"site_id", "preset", "dry_run", "client_ref", "confirm_token"}, name) {
			t.Errorf("update_privacy takes %s, which has no privacy rule", name)
		}
	}
}

// TestUpdatePrivacy: tightening needs a confirmation (T1, an approval under propose), tightening that drops events and
// shortening the retention an approval (T2), loosening and very broad exclusions are refused with the settings page;
// the change runs as planned.
func TestUpdatePrivacy(t *testing.T) {
	url, d, _ := writeServer(t)
	pat, agent := connect(t, url, "pat"), connect(t, url, "agent")
	tighten := map[string]any{"site_id": 1, "consent_mode": "cookieless", "excluded_query_params": []string{"email"}, "respect_dnt": true}
	if r := writeCall(t, pat, "update_privacy", with(tighten, "dry_run", true)); r.Tier != "T1" || len(r.Diff.Fields) != 2 {
		t.Errorf("tighten dry_run = %+v", r) // respect_dnt is already on
	}
	if r := writeCall(t, agent, "update_privacy", with(tighten, "dry_run", true)); r.Tier != "T2" {
		t.Errorf("tighten under propose = %+v", r)
	}
	ask := writeCall(t, pat, "update_privacy", tighten)
	if done := writeCall(t, pat, "update_privacy", with(tighten, "confirm_token", ask.ConfirmToken)); done.Status != "done" {
		t.Fatalf("tighten = %+v", done)
	}
	if p := d.cfg.privacy[1]; p.ConsentMode != sites.ConsentCookieless || !slices.Equal(p.ExcludedQueryParams, []string{"email"}) {
		t.Errorf("privacy = %+v", p)
	}
	// Dropping events changes data collection (concept §3 principle 4, §12): a person approves it, without step-up.
	d.cfg.mu.Lock()
	p := d.cfg.privacy[1]
	p.RespectDNT = false // on by default: as if a person had switched it off
	d.cfg.privacy[1] = p
	d.cfg.mu.Unlock()
	for _, drop := range []map[string]any{{"consent_mode": "required"}, {"excluded_ips": []string{"203.0.113.0/24"}},
		{"excluded_user_agents": []string{"pingdom"}}, {"accept_without_key": false}, {"respect_dnt": true, "store_ip_none": true}} {
		r := writeCall(t, pat, "update_privacy", with(drop, "site_id", 1))
		if r.Status != "approval_pending" || r.Tier != "T2" || !strings.Contains(r.Summary, "drop") {
			t.Errorf("drop %v = %+v", drop, r)
		}
		if a := d.approvals.list[len(d.approvals.list)-1]; a.Destructive || a.StepUp() {
			t.Errorf("drop %v: approval needs step-up %+v", drop, a)
		}
	}
	for _, broad := range []map[string]any{{"excluded_ips": []string{"0.0.0.0/0"}}, {"excluded_ips": []string{"10.0.0.0/7"}},
		{"excluded_ips": []string{"::/0"}}, {"excluded_ips": []string{"2001:db8::/31"}}, {"excluded_user_agents": []string{"bot"}},
		{"excluded_user_agents": []string{"Mozilla"}}, {"excluded_user_agents": []string{"safari"}}} {
		res, text := call(t, pat, "update_privacy", with(broad, "site_id", 1))
		if !res.IsError || !strings.Contains(text, "too broad") || !strings.Contains(text, "/settings/privacy?site=1") {
			t.Errorf("broad %v: %v %s", broad, res.IsError, text)
		}
	}
	if r := writeCall(t, pat, "update_privacy", map[string]any{"site_id": 1, "excluded_ips": []string{"10.0.0.0/8", "2001:db8::/32"},
		"excluded_user_agents": []string{"uptimerobot"}, "dry_run": true}); r.Tier != "T2" {
		t.Errorf("narrow enough = %+v", r)
	}
	if r := writeCall(t, pat, "update_privacy", map[string]any{"site_id": 1, "retention_months": 6}); r.Status != "approval_pending" ||
		r.Tier != "T2" || !strings.Contains(r.Summary, "Shorten the retention") {
		t.Errorf("shorten = %+v", r)
	}
	for _, loosen := range []map[string]any{{"retention_months": 37}, {"excluded_query_params": []string{}}, {"consent_mode": "optional"},
		{"allowed_hosts": []string{"evil.example"}}, {"visitor_log_enabled": true}, {"preset": "standard", "user_id_enabled": true}} {
		res, text := call(t, pat, "update_privacy", with(loosen, "site_id", 1))
		if !res.IsError || !strings.Contains(text, "loosens privacy") || !strings.Contains(text, "/settings/privacy?site=1") {
			t.Errorf("loosen %v: %v %s", loosen, res.IsError, text)
		}
	}
	if res, text := call(t, pat, "update_privacy", map[string]any{"site_id": 1, "consent_mode": "cookieless"}); !res.IsError || !strings.Contains(text, "nothing to change") {
		t.Errorf("no change: %s", text)
	}
}

// TestP3Tiers: the tier of each P3 write per write_mode (dry_run shows it), and which of them may be steps of
// apply_config_plan or changes of a proposal.
func TestP3Tiers(t *testing.T) {
	o, _ := withWrites(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Name: "Shop", Domain: "shop.example", Kind: sites.KindWebsite, Timezone: "UTC", Currency: "EUR"}}},
		Engine: &fakeEngine{}, Auth: auth.New(writeVerifier{}, nil)})
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	calls := map[string]map[string]any{
		"update_tracking_config": {"site_id": 1, "tracking_host": "adnek.shop.example"},
		"request_ingest_token":   {"site_id": 1, "name": "Backend"},
		"delete_site":            {"site_id": 1},
	}
	for _, tok := range []string{"deleter", "deleter-agent"} {
		cs := connect(t, srv.URL, tok)
		for name, args := range calls {
			if r := writeCall(t, cs, name, with(args, "dry_run", true)); r.Tier != "T2" || r.Status != "dry_run" {
				t.Errorf("%s %s = %+v", tok, name, r)
			}
		}
	}
	cs := connect(t, srv.URL, "deleter")
	r := writeCall(t, cs, "request_ingest_token", calls["request_ingest_token"])
	if r.Status != "approval_pending" || !strings.Contains(r.Summary, approval.IngestTokenEnv) {
		t.Errorf("request_ingest_token = %+v", r)
	}
	if r := writeCall(t, cs, "delete_site", calls["delete_site"]); r.Status != "approval_pending" || r.Diff.Action != "delete" {
		t.Errorf("delete_site = %+v", r)
	}
	if res, text := call(t, connect(t, srv.URL, "pat"), "delete_site", with(calls["delete_site"], "dry_run", true)); !res.IsError {
		t.Errorf("delete_site without sites:delete: %s", text)
	}
	// A plan with an outbound or trash step is one approval (T2); an ingest token is never a step or a proposed change.
	plan := map[string]any{"plan": []any{step("update_privacy", map[string]any{"site_id": 1, "store_ip_none": true}),
		step("update_tracking_config", calls["update_tracking_config"])}, "dry_run": true}
	if r := writeCall(t, cs, "apply_config_plan", plan); r.Tier != "T2" || len(r.Changes) != 2 {
		t.Errorf("plan = %+v", r)
	}
	if res, text := call(t, cs, "apply_config_plan", map[string]any{"plan": []any{step("request_ingest_token", calls["request_ingest_token"])}}); !res.IsError ||
		!strings.Contains(text, "not a configuration or tracking change") {
		t.Errorf("ingest token in a plan: %s", text)
	}
	if res, text := call(t, cs, "propose", map[string]any{"title": "x", "rationale": "y",
		"changes": []any{map[string]any{"tool": "request_ingest_token", "arguments": calls["request_ingest_token"]}}}); !res.IsError {
		t.Errorf("ingest token in a proposal: %s", text)
	}
	var tl []string
	for _, s := range registry {
		if planTool(s) {
			tl = append(tl, s.Name)
		}
	}
	for _, want := range []string{"update_privacy", "update_tracking_config", "delete_site", "save_alert", "send_test_notification"} {
		if !slices.Contains(tl, want) {
			t.Errorf("%s is not a plan step", want)
		}
	}
}

// TestUpdateSiteCollection: a site's domain (an app's app id) decides which events are accepted (collector/hosts.go),
// so changing it changes data collection (concept §12): T2 in every write mode. So does a currency without an ECB rate
// on either side, which rejects amounts sent in another currency (collector/currency.go). Name, time zone, a currency
// switch between ECB currencies and a domain that only differs in spelling stay T1.
func TestUpdateSiteCollection(t *testing.T) {
	o, _ := withWrites(Options{Sites: fakeSites{1: {
		{ID: 1, OrgID: 1, Name: "Shop", Domain: "shop.example", Kind: sites.KindWebsite, Timezone: "UTC", Currency: "EUR"},
		{ID: 2, OrgID: 1, Name: "App", Domain: "com.example.my_app", Kind: sites.KindApp, Timezone: "UTC", Currency: "EUR"}}},
		Engine: &fakeEngine{}, Auth: auth.New(writeVerifier{}, nil)})
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	pat := connect(t, srv.URL, "pat")
	for _, c := range []struct {
		args map[string]any
		tier string
	}{
		{map[string]any{"site_id": 1, "domain": "www.shop.example"}, "T2"},
		{map[string]any{"site_id": 1, "name": "Shop 2", "domain": "other.example"}, "T2"},
		{map[string]any{"site_id": 2, "domain": "com.example.other_app"}, "T2"},
		{map[string]any{"site_id": 1, "currency": "ARS"}, "T2"}, // no ECB rate: EUR amounts are rejected from now on
		{map[string]any{"site_id": 1, "name": "Shop 2", "domain": "https://Shop.Example/"}, "T1"},
		{map[string]any{"site_id": 2, "name": "App 2", "domain": "COM.example.my_app"}, "T1"},
		{map[string]any{"site_id": 1, "name": "Shop 2", "timezone": "Europe/Berlin", "currency": "USD"}, "T1"},
	} {
		if r := writeCall(t, pat, "update_site", with(c.args, "dry_run", true)); r.Tier != c.tier {
			t.Errorf("update_site %v = %s, want %s", c.args, r.Tier, c.tier)
		}
	}
	// write_without_confirmation skips T1 only.
	if r := writeCall(t, connect(t, srv.URL, "skip"), "update_site", map[string]any{"site_id": 1, "domain": "other.example"}); r.Status != "approval_pending" ||
		!strings.Contains(r.Summary, "which events are accepted") {
		t.Errorf("domain change with write_without_confirmation = %+v", r)
	}
}

// TestWebhookSends: a goal.reached delivery carries one visit's channel, referrer, UTM, country, device and page
// (visitor) and the goal's value (commerce when a goal it covers has one); orders and refunds are commerce, error
// groups their text.
func TestWebhookSends(t *testing.T) {
	v := 25.0
	tl := tools{o: Options{Goals: goalList{{ID: 1, OrgID: 1, SiteID: 1, Name: "Signup"}, {ID: 2, OrgID: 1, SiteID: 1, Name: "Lead", Value: &v},
		{ID: 3, OrgID: 1, SiteID: 1, Name: "Trial", ValueMode: sites.ValueEvent}}}}
	s := sites.Site{ID: 1, OrgID: 1}
	for _, c := range []struct {
		events []string
		goals  []int64
		want   []string
	}{
		{[]string{"goal"}, []int64{1}, []string{"visitor"}},
		{[]string{"goal"}, []int64{1, 2}, []string{"visitor", "commerce"}},
		{[]string{"goal"}, []int64{3}, []string{"visitor", "commerce"}},
		{[]string{"goal"}, nil, []string{"visitor", "commerce"}}, // every goal, one with a value
		{[]string{"order", "refund"}, nil, []string{"commerce", "commerce"}},
		{[]string{"error_group"}, nil, []string{"error_text"}},
	} {
		got, err := tl.webhookSends(t.Context(), s, c.events, c.goals)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%v %v = %v %v, want %v", c.events, c.goals, got, err, c.want)
		}
	}
	tl.o.Goals = goalList{{ID: 1, OrgID: 1, SiteID: 1, Name: "Signup"}}
	if got, _ := tl.webhookSends(t.Context(), s, []string{"goal"}, nil); !slices.Equal(got, []string{"visitor"}) {
		t.Errorf("goals without values = %v", got)
	}
}

// annotationExplore lists one annotation by a member without a name (author is then the email address).
type annotationExplore struct{ *fakeExplore }

func (annotationExplore) ListAnnotations(context.Context, uint32, []uint32, string, string, sites.Owner) ([]sites.Annotation, error) {
	return []sites.Annotation{{ID: 1, SiteID: 1, Day: "2026-03-10", Note: "Deploy", Visibility: sites.SegmentOrg, Author: "alice@example.com"}}, nil
}

// TestAnnotationAuthor: an annotation's author is a member's name or email address: untrusted text in list_annotations
// and explain_change alike, and the address masked as list_members masks it.
func TestAnnotationAuthor(t *testing.T) {
	cs := insightClient(t, Options{Engine: dayEngine{}, Explore: annotationExplore{&fakeExplore{}}})
	for tool, c := range map[string]struct {
		args map[string]any
		path string
	}{
		"list_annotations": {map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-14"}, "author"},
		"explain_change": {map[string]any{"site_id": 1, "from": "2026-03-08", "to": "2026-03-14", "metric": "visits",
			"dimensions": []string{"channel"}, "min_volume": 1}, "annotations.author"},
	} {
		res, text := call(t, cs, tool, c.args)
		cols, _ := res.Meta["io.adnek/untrusted_columns"].([]any)
		if res.IsError || !slices.Contains(cols, any(c.path)) || strings.Contains(text, "alice@") || !strings.Contains(text, "a***@example.com") {
			t.Errorf("%s: %v %s", tool, cols, text)
		}
	}
}

// TestIngestTokenNoSecret: request_ingest_token plans no request at all: approving creates the token (internal/api),
// so nothing a client can read ever holds the secret.
func TestIngestTokenNoSecret(t *testing.T) {
	url, d, _ := writeServer(t)
	r := writeCall(t, connect(t, url, "pat"), "request_ingest_token", map[string]any{"site_id": 1})
	a := d.approvals.list[len(d.approvals.list)-1]
	if len(a.Changes) != 1 || a.Changes[0].IngestToken == nil || len(a.Changes[0].Requests) != 0 || !a.StepUp() || r.Tier != "T2" {
		t.Fatalf("approval = %+v", a)
	}
	b, _ := json.Marshal(r)
	if !strings.Contains(string(b), approval.IngestTokenEnv) || strings.Contains(string(b), "adks_") {
		t.Errorf("result = %s", b)
	}
}
