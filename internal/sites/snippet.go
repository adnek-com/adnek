package sites

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Snippet returns the tracking snippet of site s, the one place it is built: the UI (getSite's snippet field) and
// the bootstrap output use it, so every copy carries the site's consent mode, features and hosts
// (docs/tracking/README.md#the-snippet). s needs its Privacy (nil: the defaults). origin is the adnek base URL,
// used when the site has no tracking host. org lists the sites of s's organization (for OwnDomains); shared are the
// hosts of the org's websites included in cross-site visitors when consented ids are shared (nil: not shared).
func Snippet(origin string, s Site, org []Site, shared []string) string {
	if s.ServedHost() != "" {
		origin = "https://" + s.ServedHost()
	}
	if s.Kind == KindApp {
		return fmt.Sprintf(flutterSnippet, strings.TrimRight(origin, "/"), s.ID)
	}
	p := s.PrivacySettings()
	var b strings.Builder
	origin = strings.TrimRight(origin, "/")
	attr := func(name, value string) { fmt.Fprintf(&b, ` %s="%s"`, name, value) }
	if s.ServedHost() != "" {
		// The tracking host's neutral paths (docs/tracking/first-party.md#neutral-paths), out of filter lists' reach.
		fmt.Fprintf(&b, `<script defer src="%s/a.js" data-site="%d"`, origin, s.ID)
		attr("data-api", origin+"/e")
	} else {
		fmt.Fprintf(&b, `<script defer src="%s/adnek.js" data-site="%d"`, origin, s.ID)
	}
	switch p.ConsentMode {
	case ConsentRequired:
		attr("data-require-consent", "true")
	case ConsentCookieless: // never a stored id, whatever the page calls (CNIL preset)
		attr("data-cookieless", "true")
	}
	if s.HasFeature(FeaturePerformance) {
		attr("data-vitals", "true")
	}
	if s.HasFeature(FeatureContent) {
		attr("data-content", "true")
	}
	if s.HasFeature(FeatureErrors) {
		attr("data-errors", "true")
	}
	if s.HasFeature(FeatureForms) {
		attr("data-forms", "true")
	}
	if s.HasFeature(FeatureMedia) {
		attr("data-media", "true")
	}
	if s.HasFeature(FeatureHeatmaps) {
		attr("data-heatmaps", fmt.Sprint(cmp.Or(s.HeatmapSample, DefaultHeatmapSample)))
		if HeatmapsNeedConsent(p) {
			attr("data-heatmaps-consent", "true")
		}
	}
	if !s.HasFeature(FeatureBehavior) {
		attr("data-heartbeat", "0")
	}
	if s.Records() { // the recorder loads only for consented visitors in the sample (docs/tracking/recordings.md)
		attr("data-recordings", strconv.Itoa(cmp.Or(p.RecordingSampleRate, DefaultRecordingSampleRate)))
		if p.RecordingUnmaskText {
			attr("data-recordings-text", "true")
		}
	}
	own := OwnDomains(s, org)
	// The consent id as a cookie on the registrable domain, shared by sibling subdomains (docs/tracking/multi-domain.md):
	// only where the tracking host is first-party for that domain, the website owns the whole registrable domain (no
	// other website of the org under it: that would share an id across websites outside cross-site visitors) and an id
	// may be stored at all.
	if reg := RegistrableDomain(refHost(s.Domain)); reg != "" && !otherUnder(s, org, reg) && underHost(s.ServedHost(), reg) &&
		p.ConsentMode != ConsentCookieless {
		attr("data-cookie-domain", reg)
	}
	if len(own) > 0 {
		attr("data-domains", strings.Join(own, " "))
	}
	if xd := crossDomainHosts(s, p, shared); len(xd) > 0 {
		attr("data-cross-domain", strings.Join(xd, " "))
	}
	b.WriteString("></script>")
	return b.String()
}

// DefaultHeatmapSample is the percent of page loads that capture heatmap data on a new site.
const DefaultHeatmapSample = 10

// Snippet kinds (SnippetKind).
const (
	SnippetHTML    = "html"
	SnippetFlutter = "flutter"
)

// SnippetKind says what Snippet returns for s: the adnek.js tag for websites, the adnek_flutter setup
// (docs/tracking/mobile-apps.md) for apps.
// ponytail: Flutter only; return the Android, iOS and React Native setup by a kind parameter once those SDKs ship.
func SnippetKind(s Site) string {
	if s.Kind == KindApp {
		return SnippetFlutter
	}
	return SnippetHTML
}

// flutterSnippet: %[1]s is the tracking origin, %[2]d the site id.
const flutterSnippet = `# pubspec.yaml
dependencies:
  adnek_flutter:
    git:
      url: https://github.com/adnek-com/adnek-flutter.git
      ref: v0.1.1

// main.dart, before runApp
await Adnek.init(const AdnekConfig(endpoint: '%[1]s', siteId: %[2]d));
Adnek.captureErrors();
`

// OwnDomains are the hosts (each with its subdomains) whose links are no outlinks on s's pages, the tracker's
// data-domains: the registrable domain of s's domain, or the domain itself when another site of org lives under
// the same registrable domain (links to it stay outlinks, as its visits stay referrals: InternalReferrer), plus the
// allowed hosts.
func OwnDomains(s Site, org []Site) []string {
	own := refHost(s.Domain)
	if reg := RegistrableDomain(own); reg != "" && !otherUnder(s, org, reg) {
		own = reg
	}
	out := []string{}
	for _, h := range append([]string{own}, s.PrivacySettings().AllowedHosts...) {
		if h = refHost(h); h != "" && !slices.ContainsFunc(out, func(o string) bool { return underHost(h, o) }) {
			out = append(out, h)
		}
	}
	return out
}

// crossDomainHosts are the hosts whose links carry the consented visitor id (data-cross-domain): the site's domain
// and allowed hosts with cross-domain linking, plus the shared hosts of cross-site visitors with consented ids
// (unless the site is not included or a compliance preset pauses it, CrossSiteConflict). None for cookieless sites.
func crossDomainHosts(s Site, p Privacy, shared []string) []string {
	if p.ConsentMode == ConsentCookieless {
		return nil
	}
	var out []string
	if p.CrossDomain {
		out = append([]string{s.Domain}, p.AllowedHosts...)
	}
	if len(shared) > 0 && s.CrossSite && CrossSiteConflict(p) == "" {
		out = append(out, shared...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// otherUnder reports whether another website of org has its domain under reg.
func otherUnder(s Site, org []Site, reg string) bool {
	return slices.ContainsFunc(org, func(o Site) bool { return o.ID != s.ID && o.Kind != KindGroup && underHost(refHost(o.Domain), reg) })
}
