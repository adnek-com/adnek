package mcpserver

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// readParity maps every REST read endpoint the SPA calls to the MCP tool that answers the same question
// (api-mcp-design §3: read parity with the UI).
var readParity = map[string]string{
	"GET /api/v1/sites":                               "list_sites",
	"GET /api/v1/sites/{id}":                          "list_sites",
	"GET /api/v1/catalog":                             "get_catalog",
	"GET /api/v1/orgs/{id}/calculated-metrics":        "get_catalog",
	"GET /api/v1/orgs/{id}/channel-rules":             "get_catalog",
	"POST /api/v1/query":                              "query",
	"POST /api/v1/sites/{id}/widget-data":             "query", // a widget is a saved semantic query (list_dashboards)
	"POST /api/v1/query/export":                       "export_report",
	"POST /api/v1/sites/{id}/report.pdf":              "export_report",
	"GET /api/v1/sites/{id}/live":                     "get_realtime",
	"POST /api/v1/sites/{id}/transitions":             "get_transitions",
	"GET /api/v1/sites/{id}/exceptions/{fingerprint}": "get_exception",
	"GET /api/v1/sites/{id}/error-groups":             "list_error_groups",
	"GET /api/v1/sites/{id}/goals":                    "list_goals",
	"GET /api/v1/sites/{id}/custom-dimensions":        "list_custom_dimensions",
	"GET /api/v1/sites/{id}/event-props":              "list_event_props",
	"GET /api/v1/sites/{id}/funnels":                  "list_funnels",
	"POST /api/v1/sites/{id}/funnels/{funnelId}/run":  "run_funnel",
	"POST /api/v1/sites/{id}/funnels/run":             "run_funnel", // the overview runs every funnel; run_funnel one
	"GET /api/v1/segments":                            "list_segments",
	"GET /api/v1/custom-reports":                      "list_reports",
	"GET /api/v1/annotations":                         "list_annotations",
	"POST /api/v1/sites/{id}/insights":                "get_insights",
	"GET /api/v1/own-website-traffic":                 "get_own_website_traffic",
	"GET /api/v1/journeys":                            "get_journeys",
	"POST /api/v1/sites/{id}/retention":               "get_retention",
	"POST /api/v1/sites/{id}/heatmap":                 "get_heatmap",
	"POST /api/v1/sites/{id}/attribution":             "get_attribution",
	"POST /api/v1/sites/{id}/paths":                   "get_paths",
	"POST /api/v1/sites/{id}/experiments":             "get_experiments",
	"GET /api/v1/sites/{id}/bots":                     "get_bots",
	"GET /api/v1/sites/{id}/ai-traffic":               "get_ai_traffic",
	"GET /api/v1/sites/{id}/forms":                    "get_forms",
	"GET /api/v1/sites/{id}/media":                    "get_media",
	"GET /api/v1/sites/{id}/recordings":               "list_recordings",
	"GET /api/v1/sites/{id}/visits":                   "list_visits",
	"GET /api/v1/sites/{id}/visits/{visit_id}":        "get_visit",
	"GET /api/v1/sites/{id}/visitors/{visitor_id}":    "get_visitor_profile",
	"GET /api/v1/sites/{id}/users/{user_id}":          "get_visitor_profile",
	"GET /api/v1/dashboards":                          "list_dashboards",
	"GET /api/v1/dashboards/{id}":                     "list_dashboards",
	"GET /api/v1/sites/{id}/alerts":                   "list_alerts",
	"GET /api/v1/orgs/{id}/reports":                   "list_scheduled_reports",
	"GET /api/v1/sites/{id}/orders":                   "list_orders",
	"GET /api/v1/sites/{id}/subscriptions":            "get_subscriptions",
	"GET /api/v1/sites/{id}/privacy":                  "get_site_state", // read only; changes stay in the UI
	"GET /api/v1/sites/{id}/keys":                     "get_site_state", // names and last four characters, as REST
	"GET /api/v1/sites/{id}/drops":                    "verify_install",
	"GET /api/v1/orgs/{org_id}/members":               "list_members",      // masked email addresses; off unless the MCP ceiling has members:read
	"GET /api/v1/orgs/{org_id}/audit-events":          "list_audit_events", // without addresses; off unless the MCP ceiling has audit:read
	"GET /api/v1/orgs/{org_id}/audit-events/export":   "list_audit_events", // the same events as a CSV download
	// Writes the SPA sends with a read permission (private objects need only stats:read): the config tools.
	"POST /api/v1/segments":              "save_segment",
	"PATCH /api/v1/segments/{id}":        "save_segment",
	"DELETE /api/v1/segments/{id}":       "delete_segment",
	"POST /api/v1/custom-reports":        "save_report",
	"PATCH /api/v1/custom-reports/{id}":  "save_report",
	"DELETE /api/v1/custom-reports/{id}": "delete_report",
	"POST /api/v1/dashboards":            "save_dashboard",
	"PATCH /api/v1/dashboards/{id}":      "save_dashboard",
	"DELETE /api/v1/dashboards/{id}":     "delete_dashboard",
}

// readExcluded lists the SPA's REST reads that deliberately have no MCP tool, with the reason.
// Reasons: never via MCP (api-mcp-design §3: IAM, credentials, security and privacy policies; a hijacked agent must not
// widen its access or read secrets), not data (sign-in and invitation flows, editor helpers, public pages), or a
// write that the SPA sends with a read permission and no config tool covers.
var readExcluded = map[string]string{
	"GET /api/v1/auth/setup":                                  "first-run setup flow, unauthenticated",
	"GET /api/v1/invitations/{token}":                         "invitation acceptance flow, unauthenticated",
	"GET /api/v1/public/dashboards/{token}":                   "public share page; the dashboard itself: list_dashboards",
	"GET /api/v1/me":                                          "IAM: own account",
	"GET /api/v1/me/oauth-grants":                             "credentials: connected apps",
	"GET /api/v1/me/approvals":                                "approvals are decided by a person in adnek; get_approval reads the own ones",
	"GET /api/v1/approvals/{id}":                              "approvals are decided by a person in adnek; get_approval reads the own ones",
	"GET /api/v1/orgs/{org_id}/approvals":                     "approvals are decided by a person in adnek; get_approval reads the own ones",
	"GET /api/v1/orgs/{org_id}/trash":                         "restoring from the trash is UI only (T3); trashed sites are hidden from every tool",
	"GET /api/v1/me/passkeys":                                 "credentials: passkeys",
	"GET /api/v1/me/preferences":                              "UI preferences of the signed-in user",
	"GET /api/v1/me/sessions":                                 "credentials: sign-in sessions",
	"GET /api/v1/me/tokens":                                   "credentials: personal tokens",
	"GET /api/v1/roles":                                       "IAM: role definitions",
	"GET /api/v1/instance/audit-events":                       "instance administration",
	"GET /api/v1/instance/audit-events/export":                "instance administration",
	"GET /api/v1/instance/audit-events/verify":                "instance administration",
	"GET /api/v1/orgs/{org_id}/audit-events/verify":           "audit log integrity check for people and operators (adnek audit verify); an agent reads the events with list_audit_events",
	"GET /api/v1/instance/orgs":                               "instance administration",
	"GET /api/v1/orgs/{org_id}":                               "organization settings and privacy policy (cross-site visitors)",
	"GET /api/v1/orgs/{org_id}/data-export":                   "raw export settings with bucket credentials",
	"GET /api/v1/orgs/{org_id}/invitations":                   "IAM: invitations",
	"GET /api/v1/orgs/{org_id}/policies":                      "security policies, including the MCP policies themselves",
	"GET /api/v1/orgs/{org_id}/service-accounts":              "IAM: service accounts",
	"GET /api/v1/orgs/{org_id}/service-accounts/{id}/tokens":  "credentials: service tokens",
	"GET /api/v1/orgs/{org_id}/sso":                           "IAM: SSO configuration",
	"GET /api/v1/orgs/{org_id}/tokens":                        "credentials: organization tokens",
	"GET /api/v1/orgs/{org_id}/oauth-grants":                  "credentials: connected apps of the organization",
	"GET /api/v1/orgs/{org_id}/embed-profiles":                "credentials: what embed tokens may do (MCP concept §9: never over MCP)",
	"GET /api/v1/orgs/{id}/notification-channels":             "notification channel endpoints (Slack, Teams, webhook hosts)",
	"GET /api/v1/orgs/{id}/notification-recipients":           "member email addresses (recipient picker)",
	"GET /api/v1/orgs/{id}/deliveries":                        "delivery log with recipient addresses and error texts",
	"GET /api/v1/sites/{id}/webhooks":                         "webhook endpoints that send data out (config tools, planned)",
	"GET /api/v1/sites/{id}/store-endpoints":                  "credentials: store notification endpoints (secret URLs)",
	"GET /api/v1/sites/{id}/tracking-host":                    "tracking host setup (DNS, certificates); update_tracking_config is P3 (T2)",
	"GET /api/v1/sites/{id}/site-search":                      "site search parameters (a setting): set_site_search shows them in its diff",
	"POST /api/v1/dashboards/{id}/duplicate":                  "write: copies a dashboard (save_dashboard with the widgets of list_dashboards)",
	"GET /api/v1/sites/{id}/recordings/{recording_id}":        "recording replay data (what the visitor saw): UI player only",
	"GET /api/v1/sites/{id}/recordings/{recording_id}/events": "recording replay data (what the visitor saw): UI player only",
	"GET /api/v1/dashboards/{id}/shares":                      "public share links of a dashboard (shares:manage)",
	"GET /api/v1/privacy/presets":                             "static privacy preset texts for the settings page",
	"GET /api/v1/site-domain-check":                           "add-website form helper (sites:create)",
	"POST /api/v1/sites/{id}/funnels/preview":                 "funnel editor dry run of an unsaved definition; saved funnels: run_funnel",
	"POST /api/v1/sites/{id}/alerts/preview":                  "alert editor dry run; unusual days: get_anomalies",
	"POST /api/v1/orgs/{id}/reports/preview":                  "renders a report email (HTML) for the editor; the figures: query",
	"POST /api/v1/orgs/{id}/reports/{reportId}/test":          "write: sends a test email",
}

var (
	spaCall  = regexp.MustCompile(`\b(GET|POST|PUT|PATCH|DELETE)\(\s*'(/api/v1/[^']+)'`)
	spaFetch = regexp.MustCompile("fetch\\(`(/api/v1/[^`?]+)")
	param    = regexp.MustCompile(`\{[^}]*\}|\$\{[^}]*\}`)
)

// spaEndpoints returns the "METHOD /path" of every REST call in web/src (openapi-fetch calls, and raw fetch calls,
// which the SPA only makes for GETs: the public dashboard and the /live stream).
func spaEndpoints(t *testing.T) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	err := filepath.WalkDir("../../web/src", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.Contains(path, ".test.") || strings.HasSuffix(path, ".gen.ts") ||
			(!strings.HasSuffix(path, ".ts") && !strings.HasSuffix(path, ".tsx")) {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range spaCall.FindAllStringSubmatch(string(b), -1) {
			out[m[1]+" "+m[2]] = true
		}
		for _, m := range spaFetch.FindAllStringSubmatch(string(b), -1) {
			out["GET "+m[1]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestRESTReadParity fails when the SPA calls a REST read endpoint (a GET, or any operation whose x-adnek-permission
// is a *:read permission, e.g. POST /query) that neither maps to a registered MCP tool nor sits on readExcluded.
func TestRESTReadParity(t *testing.T) {
	b, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			Perm string `json:"x-adnek-permission"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	type op struct{ path, perm string }
	ops := map[string]op{} // "METHOD /path/{}" -> spec path and permission
	for path, methods := range spec.Paths {
		for m, o := range methods {
			ops[strings.ToUpper(m)+" "+param.ReplaceAllString(path, "{}")] = op{path, o.Perm}
		}
	}
	used := map[string]bool{}
	for call := range spaEndpoints(t) {
		o, ok := ops[param.ReplaceAllString(call, "{}")]
		if !ok {
			if strings.HasPrefix(call, "GET ") {
				t.Errorf("the SPA calls %s, which is not in api/openapi.json", call)
			}
			continue
		}
		key := strings.SplitN(call, " ", 2)[0] + " " + o.path
		if !strings.HasPrefix(key, "GET ") && !strings.HasSuffix(o.perm, ":read") {
			continue // a write
		}
		used[key] = true
		tool, mapped := readParity[key]
		_, excluded := readExcluded[key]
		switch {
		case mapped && excluded:
			t.Errorf("%s is both mapped and excluded", key)
		case mapped && specs[tool] == nil:
			t.Errorf("%s maps to %s, which is not a registered MCP tool", key, tool)
		case !mapped && !excluded:
			t.Errorf("the SPA reads %s (%s): add an MCP tool and map it in readParity, or add it to readExcluded with a reason", key, o.perm)
		}
	}
	for _, m := range []map[string]string{readParity, readExcluded} {
		for key := range m {
			if !used[key] {
				t.Errorf("%s is listed but no longer read by the SPA: remove it", key)
			}
		}
	}
}
