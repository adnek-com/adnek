package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Tracking integration (MCP concept §7, use case 2): get_tracking_setup tells a coding agent what to put into the
// project, verify_install tells it whether events arrive. Counts, booleans and codes only: verify_install never
// returns a string a visitor sent (§10 risk 1); it only compares the caller's own names against the data.

// TrackingSetupInput is the argument of get_tracking_setup.
type TrackingSetupInput struct {
	SiteID   uint32 `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	Platform string `json:"platform,omitempty" jsonschema:"html, npm, nextjs, react, vue, flutter, android, ios or react_native; default html for websites, flutter for apps."`
}

// SetupStep is one step of an installation.
type SetupStep struct {
	Title string `json:"title"`
	File  string `json:"file,omitempty" doc:"Where the code goes."`
	Code  string `json:"code,omitempty"`
}

// TrackingSetupOutput is the result of get_tracking_setup.
type TrackingSetupOutput struct {
	SiteID           uint32      `json:"site_id"`
	Kind             string      `json:"kind"`
	Platform         string      `json:"platform"`
	Endpoint         string      `json:"endpoint" doc:"The tracking origin."`
	Snippet          string      `json:"snippet" doc:"The site's snippet (websites) or SDK setup (apps), as the UI shows it."`
	Steps            []SetupStep `json:"steps"`
	ConsentMode      string      `json:"consent_mode"`
	Consent          string      `json:"consent"`
	AcceptWithoutKey bool        `json:"accept_without_key" doc:"false: events need a publishable key (adkw_…)."`
	Keys             []KeyInfo   `json:"publishable_keys" doc:"Active keys, without the key itself."`
	KeyNote          string      `json:"key_note"`
	Verify           string      `json:"verify"`
	SettingsURL      string      `json:"settings_url"`
	TrackingHostNote string      `json:"tracking_host_note,omitempty" doc:"Set while the tracking host is pending: endpoint and snippet use the adnek host until a person verifies it."`
}

// VerifyInstallInput is the argument of verify_install.
type VerifyInstallInput struct {
	SiteID       uint32   `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	Since        string   `json:"since,omitempty" jsonschema:"Count from this time: RFC 3339 (2026-12-14T10:05:00Z) or a day YYYY-MM-DD (UTC midnight), at most 7 days back; default one hour ago. Counted in whole hours, from the start of since's hour (UTC)."`
	Marker       string   `json:"marker,omitempty" jsonschema:"A custom event name you sent once to prove this install, e.g. adnek_install_check_7f3a; marker_seen says whether it arrived."`
	ExpectEvents []string `json:"expect_events,omitempty" jsonschema:"Up to 20 custom event names the integration should send; expected lists each with its count."`
}

// ExpectedEvent is one of the caller's expected event names with its count.
type ExpectedEvent struct {
	Name  string `json:"name" doc:"As you sent it in expect_events."`
	Count int64  `json:"count"`
	Seen  bool   `json:"seen"`
}

// CodeCount is a code (a platform, an app version) with the visits that carried it.
type CodeCount struct {
	Code   string `json:"code"`
	Visits int64  `json:"visits"`
}

// VerifyInstallOutput is the result of verify_install.
type VerifyInstallOutput struct {
	SiteID      uint32          `json:"site_id"`
	CountedFrom string          `json:"counted_from"`
	Receiving   bool            `json:"receiving" doc:"Any visit, pageview or event since counted_from."`
	LastEventAt *time.Time      `json:"last_event_at"`
	Counts      Counts          `json:"counts"`
	MarkerSeen  *bool           `json:"marker_seen,omitempty"`
	MarkerCount int64           `json:"marker_count"`
	Expected    []ExpectedEvent `json:"expected"`
	Platforms   []CodeCount     `json:"platforms,omitempty" doc:"Apps: ios, android, web, macos, windows, linux."`
	AppVersions []CodeCount     `json:"app_versions,omitempty" doc:"Apps: app versions in plain version form (others count as other)."`
	SDKVersions []CodeCount     `json:"sdk_versions" doc:"Tracker or SDK and version that sent the events, e.g. web/1.4.0 or flutter/0.1.1 (versions not in plain form count as other); events without one are left out."`
	Drops       Drops           `json:"drops_last_hour"`
	Hints       []string        `json:"hints"`
}

const (
	getTrackingSetupDescription = `What to add to a project so a website or app reports to adnek: the tracking endpoint, the site's own snippet (with its consent mode, features and hosts; for apps the SDK setup), install steps with code for the platform (html, npm @adnek/tracker, nextjs, react, vue, flutter, android, ios, react_native), consent notes, and the publishable keys (adkw_…) by name and last four characters. A key is public by design but shown in full only once, when a person creates it in the UI (settings_url): this tool never creates or shows one; keys are needed only when accept_without_key is false. After integrating, send a test event with a unique name and call verify_install with it as marker.`
	verifyInstallDescription    = `Check that a tracking integration works: counts of visits, pageviews and custom events since a time (default one hour ago), whether your marker event arrived (marker_seen), a count per expected event name, for apps the platforms and app versions seen, the tracker or SDK versions that sent events (sdk_versions, e.g. web/1.4.0, flutter/0.1.1), the events the collector dropped in the last hour by reason (codes such as host, consent, dnt, bot_automation, no_key) and hints what to fix. Counts, booleans and codes only: no page, title or other text sent by visitors. Data appears a few seconds after it is sent; call again after a fix.`
)

var setupPlatforms = []string{"html", "npm", "nextjs", "react", "vue", "flutter", "android", "ios", "react_native"}

// snippet builds the site's snippet as the UI shows it (api snippet.go): with its privacy settings, the org's sites
// and, when cross-site visitors share consented ids, the shared hosts.
func (t tools) snippet(ctx context.Context, s sites.Site, pr sites.Privacy) (string, error) {
	s.Privacy = &pr
	org, err := t.o.Sites.ListSitesByOrg(ctx, s.OrgID)
	if err != nil {
		return "", err
	}
	var shared []string
	if t.o.CrossSite != nil && s.CrossSite {
		v, err := t.o.CrossSite.OrgCrossSite(ctx, s.OrgID)
		if err == nil && v.Consented {
			shared, err = t.o.State.CrossSiteHosts(ctx, s.OrgID)
		}
		if err != nil {
			return "", err
		}
	}
	return sites.Snippet(t.o.BaseURL, s, org, shared), nil
}

// attr is the value of a snippet attribute ("" when absent).
func attr(snippet, name string) string {
	_, v, ok := strings.Cut(snippet, " "+name+`="`)
	if !ok {
		return ""
	}
	v, _, _ = strings.Cut(v, `"`)
	return v
}

func (t tools) getTrackingSetup(ctx context.Context, req *mcp.CallToolRequest, in TrackingSetupInput) (*mcp.CallToolResult, TrackingSetupOutput, error) {
	_, list, err := t.sites(ctx, req, authz.SitesRead, in.SiteID)
	if err != nil {
		return nil, TrackingSetupOutput{}, err
	}
	s := list[0]
	if s.Kind == sites.KindGroup {
		return nil, TrackingSetupOutput{}, errors.New("a group is not tracked; ask for one of its websites or apps (site_ids in list_sites)")
	}
	app := s.Kind == sites.KindApp
	platform := in.Platform
	if platform == "" {
		platform = map[bool]string{true: "flutter", false: "html"}[app]
	}
	if !slices.Contains(setupPlatforms, platform) {
		return nil, TrackingSetupOutput{}, fmt.Errorf("platform must be one of %s", strings.Join(setupPlatforms, ", "))
	}
	if web := slices.Index(setupPlatforms, platform) < 5; web == app {
		return nil, TrackingSetupOutput{}, fmt.Errorf("site %d is %s; platform %s is for %s", s.ID,
			map[bool]string{true: "an app", false: "a website"}[app], platform, map[bool]string{true: "websites", false: "apps"}[web])
	}
	pr, err := t.o.State.GetPrivacy(ctx, s.OrgID, s.ID)
	if err != nil {
		slog.ErrorContext(ctx, "get_tracking_setup: privacy", "err", err)
		return nil, TrackingSetupOutput{}, unavailable("could not read the privacy settings")
	}
	snippet, err := t.snippet(ctx, s, pr)
	if err != nil {
		slog.ErrorContext(ctx, "get_tracking_setup: snippet", "err", err)
		return nil, TrackingSetupOutput{}, unavailable("could not build the snippet")
	}
	keys, err := t.keys(ctx, s)
	if err != nil {
		return nil, TrackingSetupOutput{}, err
	}
	origin := api.TrackingOrigin(t.o.BaseURL, s)
	out := TrackingSetupOutput{SiteID: s.ID, Kind: cmp.Or(s.Kind, sites.KindWebsite), Platform: platform, Endpoint: origin,
		Snippet: snippet, Steps: setupSteps(platform, s.ID, origin, snippet), ConsentMode: pr.ConsentMode,
		Consent: consentNote(pr.ConsentMode, app), AcceptWithoutKey: pr.AcceptWithoutKey, Keys: keys,
		SettingsURL: t.settingsURL("tracking", s.ID)}
	switch {
	case !pr.AcceptWithoutKey && len(keys) == 0:
		out.KeyNote = "This site accepts only events with a publishable key, and it has none: a person creates one at " + t.settingsURL("keys", s.ID) + " and gives it to you (it is shown once)."
	case !pr.AcceptWithoutKey:
		out.KeyNote = "This site accepts only events with a publishable key: use the full key (adkw_…) a person copied when creating it (names and last four characters above); a lost key is replaced at " + t.settingsURL("keys", s.ID) + "."
	default:
		out.KeyNote = "No key is needed: this site accepts events without one."
	}
	if s.TrackingHost != "" && !s.TrackingHostVerified {
		out.TrackingHostNote = "The tracking host " + s.TrackingHost + " is pending: until a person adds its DNS TXT record and verifies it at " +
			t.settingsURL("tracking", s.ID) + ", the endpoint and the snippet use the adnek host. Re-run get_tracking_setup after verification for the first-party snippet."
	}
	marker := "adnek_install_check"
	call := map[string]string{"html": "adnek('event', '%s')", "npm": "event('%s')", "nextjs": "window.adnek?.('event', '%s')",
		"react": "window.adnek?.('event', '%s')", "vue": "window.adnek?.('event', '%s')",
		"flutter": "Adnek.instance.trackEvent('%s')", "android": `Adnek.trackEvent("%s")`, "ios": `Adnek.trackEvent("%s")`,
		"react_native": "Adnek.trackEvent('%s')"}[platform]
	out.Verify = "Run the site or app once, send " + fmt.Sprintf(call, marker+"_<random>") +
		", then call verify_install with site_id " + strconv.FormatUint(uint64(s.ID), 10) + " and that name as marker."
	return nil, out, nil
}

// setupSteps are the install steps of a platform (docs/tracking/README.md, docs/tracking/mobile-apps.md, the SDK
// READMEs and the UI's install guides).
func setupSteps(platform string, siteID uint32, origin, snippet string) []SetupStep {
	id := strconv.FormatUint(uint64(siteID), 10)
	switch platform {
	case "html":
		return []SetupStep{{Title: "Paste the snippet into the shared <head> template of every page. Nothing else is needed.", File: "<head>", Code: snippet}}
	case "npm":
		opts := "site: " + id + ", api: '" + origin + "/api/event'"
		if attr(snippet, "data-require-consent") == "true" {
			opts += ", requireConsent: true"
		}
		if attr(snippet, "data-cookieless") == "true" {
			opts += ", cookieless: true"
		}
		if d := attr(snippet, "data-domains"); d != "" {
			opts += ", domains: ['" + strings.ReplaceAll(d, " ", "', '") + "']"
		}
		return []SetupStep{
			{Title: "Install the package (instead of the snippet, never both). If the registry does not have it yet, use platform html.", Code: "npm install @adnek/tracker"},
			{Title: "Initialise it once in the browser, before the first render. Copy further options from the snippet's data-* attributes.", File: "src/main.ts",
				Code: "import { init } from '@adnek/tracker'\n\ninit({ " + opts + " })"},
		}
	case "nextjs":
		next := strings.Replace(strings.Replace(snippet, "<script defer ", "<Script ", 1), "></script>", ` strategy="afterInteractive" />`, 1)
		return []SetupStep{{Title: "Load the script once in the root layout (App Router; Pages Router: pages/_document.tsx). Route changes are tracked; do not send pageviews yourself.",
			File: "app/layout.tsx", Code: "import Script from 'next/script'\n\nexport default function RootLayout({ children }: { children: React.ReactNode }) {\n  return (\n    <html lang=\"en\">\n      <body>\n        {children}\n        " + next + "\n      </body>\n    </html>\n  )\n}"}}
	case "react":
		return []SetupStep{
			{Title: "Vite or Create React App: put the snippet into index.html. Route changes are tracked; do not send pageviews yourself.", File: "index.html", Code: snippet},
			{Title: "Optional: a typed helper for custom events.", File: "src/analytics.ts",
				Code: "type Props = Record<string, string | number | boolean>\ndeclare global {\n  interface Window { adnek?: (cmd: string, ...args: unknown[]) => void }\n}\nexport const track = (name: string, opts?: { value?: number; props?: Props }) => window.adnek?.('event', name, opts)"},
		}
	case "vue":
		return []SetupStep{
			{Title: "Vue (Vite): put the snippet into index.html.", File: "index.html", Code: snippet},
			{Title: "Nuxt: add the script to the app head instead (same data-* attributes as the snippet).", File: "nuxt.config.ts",
				Code: "export default defineNuxtConfig({\n  app: {\n    head: {\n      script: [{ src: '" + origin + "/adnek.js', defer: true, 'data-site': '" + id + "' }],\n    },\n  },\n})"},
		}
	case "flutter":
		return []SetupStep{
			{Title: "Add the package.", File: "pubspec.yaml", Code: "dependencies:\n  adnek_flutter:\n    git:\n      url: https://github.com/adnek-com/adnek-flutter.git\n      ref: v0.1.1"},
			{Title: "Start it before runApp; add the navigator observer for screen views.", File: "lib/main.dart",
				Code: "import 'package:adnek_flutter/adnek_flutter.dart';\n\nFuture<void> main() async {\n  await Adnek.init(const AdnekConfig(endpoint: '" + origin + "', siteId: " + id + "));\n  Adnek.captureErrors();\n  runApp(const MyApp());\n}\n\n// In your MaterialApp:\n// navigatorObservers: [AdnekNavigatorObserver()],"},
		}
	case "android":
		return []SetupStep{
			{Title: "Add JitPack (until the SDK is on Maven Central).", File: "settings.gradle.kts", Code: "dependencyResolutionManagement {\n    repositories {\n        google()\n        mavenCentral()\n        maven(\"https://jitpack.io\")\n    }\n}"},
			{Title: "Add the dependency.", File: "app/build.gradle.kts", Code: "dependencies {\n    implementation(\"com.github.adnek-com:adnek-android:v0.1.1\")\n}"},
			{Title: "Start it in your Application class.", File: "App.kt",
				Code: "class App : Application() {\n    override fun onCreate() {\n        super.onCreate()\n        Adnek.init(this, AdnekConfig(endpoint = \"" + origin + "\", siteId = " + id + "))\n    }\n}"},
		}
	case "ios":
		return []SetupStep{
			{Title: "Add the Swift package https://github.com/adnek-com/adnek-ios from 0.1.1 (Xcode: File › Add Package Dependencies…).", File: "Package.swift",
				Code: ".package(url: \"https://github.com/adnek-com/adnek-ios\", from: \"0.1.1\")"},
			{Title: "Start it when the app launches; mark screens with .adnekScreen.", File: "App.swift",
				Code: "import Adnek\n\ninit() {\n    Adnek.start(AdnekConfig(endpoint: URL(string: \"" + origin + "\")!, siteID: " + id + ", captureCrashes: true))\n}"},
		}
	default: // react_native
		return []SetupStep{
			{Title: "Install from GitHub (until the package is on npm), with async storage.", Code: "npm install github:adnek-com/adnek-react-native#v0.1.1 @react-native-async-storage/async-storage"},
			{Title: "Start it once at app start.", File: "App.tsx",
				Code: "import { Adnek } from '@adnek/react-native'\n\nAdnek.init({ endpoint: '" + origin + "', siteId: " + id + " })\nAdnek.captureErrors()"},
		}
	}
}

// consentNote says what the consent mode means for the integration.
func consentNote(mode string, app bool) string {
	call := "adnek('consent', true) (false when the visitor declines or withdraws), on every page load while consent stands"
	if app {
		call = "setConsent(true) in the SDK (false when withdrawn)"
	}
	switch mode {
	case sites.ConsentRequired:
		return "Consent is required: events without consent are dropped (reason consent). Call " + call + " from your consent banner."
	case sites.ConsentCookieless:
		return "Cookieless: no id is ever stored and consent is ignored; no banner call is needed."
	}
	return "Consent is optional: without it adnek counts cookieless; with it (" + call + ") a visitor keeps one id across days."
}

// plainVersion is a version in plain form: up to four numbers, optionally a pre-release label with a number or a
// commit hash (1.4.0, 2.0.0-rc.1, 0.0.0-develop-abc1234). verify_install counts every other value as other, so no
// text a client sent reaches the model (the stored forms allow free text after the number).
var plainVersion = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,6}){0,3}(-(alpha|beta|rc|pre|dev|develop|test|snapshot|nightly)([.-]?[0-9a-f]{1,12})?)?$`)

// versionCode is v without build metadata (+…) when it is a plainVersion, else other.
func versionCode(v string) string {
	v, _, _ = strings.Cut(v, "+")
	if !plainVersion.MatchString(v) {
		return "other"
	}
	return v
}

// sdkCode is a stored SDK value as <name>/<plain version> (event.CleanSDK: the name is lower-case letters, digits and
// -, at most 20), other when the version is not plain, "" when there is none.
func sdkCode(v string) string {
	name, ver, ok := strings.Cut(event.CleanSDK(v), "/")
	if !ok {
		return ""
	}
	if ver = versionCode(ver); ver == "other" {
		return "other"
	}
	return name + "/" + ver
}

// appPlatforms are the platform codes of the app context (collector).
var appPlatforms = []string{"ios", "android", "web", "macos", "windows", "linux"}

// dropHints says what to do about a drop reason.
var dropHints = map[string]string{
	"host":           "Events came from a host that is not the site's domain, one of its subdomains or an allowed host (localhost included): a person adds the host under Settings › Privacy › Allowed hosts.",
	"tracking_host":  "The site accepts events only through its tracking host: load the script from the tracking host (endpoint).",
	"no_key":         "The site accepts only events with a publishable key: send the key (key_note in get_tracking_setup).",
	"key_origin":     "The key does not allow this page's origin: a person adds the origin to the key's allowed origins.",
	"consent":        "Consent is required and the events came without it: call the consent function after the visitor accepts.",
	"dnt":            "The test browser sends Do Not Track or Global Privacy Control, which this site respects: test without it.",
	"optout":         "This browser opted out of tracking: test in another browser profile.",
	"ip":             "The request address is on the site's excluded IP list: test from another network.",
	"user_agent":     "The user agent is on the site's excluded user agent list.",
	"rate":           "Too many events in a short time: slow down the test.",
	"stale":          "Events older than 24 hours are dropped: check the device clock.",
	"bot_automation": "The requests looked automated (headless browser, HTTP library, curl): test in a normal browser.",
	"bot_no_ua":      "The requests had no user agent: send one.",
}

func (t tools) verifyInstall(ctx context.Context, req *mcp.CallToolRequest, in VerifyInstallInput) (*mcp.CallToolResult, VerifyInstallOutput, error) {
	p, list, err := t.sites(ctx, req, authz.SitesRead, in.SiteID)
	if err != nil {
		return nil, VerifyInstallOutput{}, err
	}
	s := list[0]
	if s.Kind == sites.KindGroup {
		return nil, VerifyInstallOutput{}, errors.New("a group is not tracked; verify one of its websites or apps")
	}
	now := time.Now().UTC()
	since := now.Add(-time.Hour)
	if in.Since != "" {
		if since, err = time.Parse(time.RFC3339, in.Since); err != nil {
			if since, err = time.Parse(time.DateOnly, in.Since); err != nil {
				return nil, VerifyInstallOutput{}, errors.New("since must be an RFC 3339 time or a day YYYY-MM-DD")
			}
		}
	}
	since = since.UTC().Truncate(time.Hour)
	if since.Before(now.Add(-7*24*time.Hour)) || since.After(now) {
		return nil, VerifyInstallOutput{}, errors.New("since must lie within the last 7 days")
	}
	since, clamped := clampSince(p, since, now) // max_range_days: counted from later, said in hints
	names := slices.Clone(in.ExpectEvents)
	if len(names) > 20 {
		return nil, VerifyInstallOutput{}, errors.New("expect_events: at most 20 names")
	}
	if in.Marker != "" {
		names = append(names, in.Marker)
	}
	out := VerifyInstallOutput{SiteID: s.ID, CountedFrom: since.Format(time.RFC3339), Expected: []ExpectedEvent{},
		Drops: t.drops(ctx, s.ID), Hints: []string{}}
	out.LastEventAt = t.lastEvent(ctx, s)
	inRange := func(row []any) bool {
		at, err := time.Parse(time.RFC3339, rowString(row, 0))
		return err == nil && !at.Before(since)
	}
	// sites:read is enough for the counts of one's own install check (as GET /sites/{id}/drops); the event names
	// stay in this function.
	res, err := t.hourly(ctx, p, s, since, nil, nil)
	if err != nil {
		return nil, VerifyInstallOutput{}, err
	}
	for _, row := range res.Rows {
		if len(row) == 4 && inRange(row) {
			out.Counts.add(Counts{Visits: int64(num(row[1])), Pageviews: int64(num(row[2])), Events: int64(num(row[3]))})
		}
	}
	out.Receiving = out.Counts != Counts{}
	byName := map[string]int64{}
	if len(names) > 0 {
		res, err := t.hourly(ctx, p, s, since, []string{"events"}, []string{"event_name"},
			semantic.Filter{Dimension: "event_name", Op: "in", Values: names})
		if err != nil {
			return nil, VerifyInstallOutput{}, err
		}
		for _, row := range res.Rows {
			if len(row) == 3 && inRange(row) {
				byName[rowString(row, 1)] += int64(num(row[2]))
			}
		}
	}
	for _, n := range in.ExpectEvents {
		out.Expected = append(out.Expected, ExpectedEvent{Name: n, Count: byName[n], Seen: byName[n] > 0})
	}
	if in.Marker != "" {
		seen := byName[in.Marker] > 0
		out.MarkerSeen, out.MarkerCount = &seen, byName[in.Marker]
	}
	res, err = t.hourly(ctx, p, s, since, []string{"visits"}, []string{"sdk"})
	if err != nil {
		return nil, VerifyInstallOutput{}, err
	}
	sdks := map[string]int64{}
	for _, row := range res.Rows {
		// The collector stores only valid values; reduced to codes, as this text reaches the model.
		if v := sdkCode(rowString(row, 1)); len(row) == 3 && inRange(row) && v != "" {
			sdks[v] += int64(num(row[2]))
		}
	}
	out.SDKVersions = codeCounts(sdks)
	if s.Kind == sites.KindApp {
		res, err := t.hourly(ctx, p, s, since, []string{"visits"}, []string{"platform", "app_version"})
		if err != nil {
			return nil, VerifyInstallOutput{}, err
		}
		plat, vers := map[string]int64{}, map[string]int64{}
		for _, row := range res.Rows {
			if len(row) != 4 || !inRange(row) {
				continue
			}
			n := int64(num(row[3]))
			if pf := rowString(row, 1); slices.Contains(appPlatforms, pf) {
				plat[pf] += n
			}
			vers[versionCode(rowString(row, 2))] += n
		}
		out.Platforms, out.AppVersions = codeCounts(plat), codeCounts(vers)
	}
	out.Hints = installHints(out, in, s)
	if clamped {
		out.Hints = append(out.Hints, "This connection may read at most "+strconv.Itoa(p.Cred.Restrictions.MaxRangeDays)+
			" days: counted from "+out.CountedFrom+" instead of since.")
	}
	return nil, out, nil
}

// codeCounts sorts a count map, most first.
func codeCounts(m map[string]int64) []CodeCount {
	out := []CodeCount{}
	for c, n := range m {
		out = append(out, CodeCount{c, n})
	}
	slices.SortFunc(out, func(a, b CodeCount) int {
		return cmp.Or(cmp.Compare(b.Visits, a.Visits), strings.Compare(a.Code, b.Code))
	})
	return out
}

// installHints are fixed texts for what verify_install found.
func installHints(out VerifyInstallOutput, in VerifyInstallInput, s sites.Site) []string {
	hints := []string{}
	for _, d := range out.Drops.Reasons {
		h := dropHints[d.Reason]
		if h == "" && strings.HasPrefix(d.Reason, "bot_") {
			h = "Some requests were classified as bots (" + d.Reason + "): test in a normal browser or device."
		}
		if h != "" && !strings.HasPrefix(d.Reason, "uid_") {
			hints = append(hints, strconv.FormatInt(d.Events, 10)+" × "+d.Reason+": "+h)
		}
	}
	switch {
	case !out.Receiving && out.Drops.Dropped == 0:
		what := "the snippet loads (the browser's network tab shows a request to the endpoint's /api/event answered with 202) and data-site is " +
			strconv.FormatUint(uint64(s.ID), 10)
		if s.Kind == sites.KindApp {
			what = "the SDK is started with siteId " + strconv.FormatUint(uint64(s.ID), 10) + " and the app's endpoint, and that the app id is the site's domain or an allowed host"
		}
		hints = append(hints, "No event arrived since counted_from. Check that "+what+". Events appear a few seconds after they are sent.")
	case in.Marker != "" && out.MarkerSeen != nil && !*out.MarkerSeen:
		hints = append(hints, "Events arrive, but not the marker: check that the custom event call runs and sends exactly the marker name.")
	}
	for _, e := range out.Expected {
		if !e.Seen {
			hints = append(hints, "Expected event "+strconv.Quote(e.Name)+" has not arrived yet.")
		}
	}
	if !out.Drops.Available {
		hints = append(hints, "Drop counts are not available on this server; the site's Settings › Tracking page shows them.")
	}
	return hints
}
