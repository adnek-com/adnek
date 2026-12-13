package sites

import (
	"fmt"
	"slices"
	"strings"
)

// Kinds: what a site is, chosen at creation and never changed. A site is a website or an app; a group is a saved
// set of websites and apps of one org reported together (never tracked, no domain).
const (
	KindWebsite = "website"
	// KindApp is a mobile or desktop app: its domain and hosts are app ids (bundle id, package name).
	KindApp   = "app"
	KindGroup = "group"
)

// Features: optional report areas a site switches on or off. Core reports (Overview, Realtime, Pages, Sources,
// Locations, Devices, Events, Goals, Explorer, export, privacy and GDPR tools) are never features. Switching a feature
// off hides its reports and navigation and changes the generated snippet; collection and the API are unaffected, so
// switching it on again shows the history.
const (
	FeatureEcommerce      = "ecommerce"
	FeatureFunnels        = "funnels"
	FeatureBehavior       = "behavior"        // Transitions, Engagement; the tracker's engagement heartbeat
	FeaturePerformance    = "performance"     // Web Vitals (data-vitals)
	FeatureInternalSearch = "internal_search" // searches on the website or in the app
	FeatureContent        = "content"         // content tracking (data-content)
	FeatureForms          = "forms"           // form analytics (data-forms)
	FeatureMedia          = "media"           // media analytics (data-media)
	FeatureHeatmaps       = "heatmaps"        // click, move and scroll heatmaps (data-heatmaps, docs/tracking/heatmaps.md)
	FeatureInsights       = "insights"
	FeatureApp            = "app"           // App reports: versions, installs and updates, crashes (docs/tracking/mobile-apps.md)
	FeatureSubscriptions  = "subscriptions" // Subscriptions report (docs/tracking/subscriptions.md)
	FeatureErrors         = "errors"        // Errors: error tracking of the website and its backends (adnek-internal design/errors.md)
	// FeatureRecordings records sampled, consented visits of a website with rrweb (docs/tracking/recordings.md). The
	// collector drops recordings of sites without it, so turning it off stops storing them at once.
	FeatureRecordings = "recordings"
)

// AllFeatures lists every feature in display order.
var AllFeatures = []string{FeatureEcommerce, FeatureSubscriptions, FeatureFunnels, FeatureBehavior, FeaturePerformance,
	FeatureErrors, FeatureInternalSearch, FeatureContent, FeatureForms, FeatureMedia, FeatureHeatmaps, FeatureInsights,
	FeatureApp, FeatureRecordings}

// Presets: the purpose of a new website, asked once when it is added; a preset only seeds the features and is not
// stored.
const (
	PresetBlog    = "blog"
	PresetShop    = "shop"
	PresetSaaS    = "saas"
	PresetLanding = "landing"
)

// Presets maps each website preset to the features it switches on. Blog is the default.
var Presets = map[string][]string{
	PresetBlog:    {FeatureBehavior, FeatureInternalSearch, FeatureInsights},
	PresetShop:    {FeatureEcommerce, FeatureFunnels, FeatureBehavior, FeaturePerformance, FeatureInternalSearch, FeatureInsights},
	PresetSaaS:    {FeatureFunnels, FeatureBehavior, FeaturePerformance, FeatureErrors, FeatureInternalSearch, FeatureInsights},
	PresetLanding: {FeatureFunnels, FeatureBehavior, FeatureInternalSearch, FeatureInsights},
}

// AppFeatures are the features a new app starts with; a new group starts with the blog preset's.
var AppFeatures = []string{FeatureFunnels, FeatureBehavior, FeatureInternalSearch, FeatureInsights, FeatureApp}

// GroupFeatures are the features a new group starts with: the landing preset's (funnels across the members, the
// usual reports). The automatic group (All websites and apps) and groups made from site groups (migration 00070) too.
var GroupFeatures = []string{FeatureFunnels, FeatureBehavior, FeatureInternalSearch, FeatureInsights}

// LegacyProfile maps the profile of the 0.0.x site API ("website", "shop", "saas", "landing", "app") to a kind and
// a preset, so old create requests keep working; ok is false for anything else.
func LegacyProfile(profile string) (kind, preset string, ok bool) {
	switch profile {
	case "website":
		return KindWebsite, PresetBlog, true
	case PresetShop, PresetSaaS, PresetLanding:
		return KindWebsite, profile, true
	case KindApp:
		return KindApp, "", true
	}
	return "", "", false
}

// FeatureList returns s's features in display order.
func (s Site) FeatureList() []string {
	out := []string{}
	for _, f := range strings.Split(s.Features, ",") {
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

// HasFeature reports whether feature f is on for s.
func (s Site) HasFeature(f string) bool { return slices.Contains(s.FeatureList(), f) }

// Records reports whether s takes session recordings: a website with the recordings feature whose consent mode
// allows a persistent id. In consent mode cookieless (the CNIL exemption) consent is ignored, so it never records;
// in every other mode only visitors who consented are recorded (the collector checks each upload).
func (s Site) Records() bool {
	return s.Kind != KindApp && s.Kind != KindGroup && s.HasFeature(FeatureRecordings) &&
		s.PrivacySettings().ConsentMode != ConsentCookieless
}

// SetFeatures validates list (unknown ids are an ErrInvalidSite error, duplicates are dropped) and stores it in
// display order. The 0.0.x id "search" is accepted for internal_search.
func (s *Site) SetFeatures(list []string) error {
	on := map[string]bool{}
	for _, f := range list {
		if f == "search" {
			f = FeatureInternalSearch
		}
		if !slices.Contains(AllFeatures, f) {
			return fmt.Errorf("%w: unknown feature %q (one of %s)", ErrInvalidSite, f, strings.Join(AllFeatures, ", "))
		}
		on[f] = true
	}
	var keep []string
	for _, f := range AllFeatures {
		if on[f] {
			keep = append(keep, f)
		}
	}
	s.Features = strings.Join(keep, ",")
	return nil
}

// SetFeature switches one feature on or off.
func (s *Site) SetFeature(f string, on bool) error {
	list := slices.DeleteFunc(s.FeatureList(), func(x string) bool { return x == f })
	if on {
		list = append(list, f)
	}
	return s.SetFeatures(list)
}

// ApplyPreset sets the features a new site of s.Kind starts with ("" = website): a website's preset ("" = blog),
// an app's or a group's defaults (they take no preset).
func (s *Site) ApplyPreset(preset string) error {
	if s.Kind == "" {
		s.Kind = KindWebsite
	}
	switch {
	case s.Kind == KindApp && preset == "":
		return s.SetFeatures(AppFeatures)
	case s.Kind == KindGroup && preset == "":
		return s.SetFeatures(GroupFeatures)
	case s.Kind != KindWebsite:
		return fmt.Errorf("%w: preset is for websites only", ErrInvalidSite)
	case preset == "":
		preset = PresetBlog
	}
	feats, ok := Presets[preset]
	if !ok {
		return fmt.Errorf("%w: unknown preset %q (blog, shop, saas or landing)", ErrInvalidSite, preset)
	}
	return s.SetFeatures(feats)
}

// normalizeFeatures gives a site without a kind the kind website (and its preset's features when it has none) and
// rejects unknown kinds and features.
func (s *Site) normalizeFeatures() error {
	if s.Kind == "" {
		s.Kind = KindWebsite
	}
	if s.Kind != KindWebsite && s.Kind != KindApp && s.Kind != KindGroup {
		return fmt.Errorf("%w: unknown kind %q (website, app or group)", ErrInvalidSite, s.Kind)
	}
	if s.Features == "" {
		return s.ApplyPreset("")
	}
	return s.SetFeatures(s.FeatureList())
}

// Relations of a new domain to an existing site (RelatedSite).
const (
	RelationSubdomain  = "subdomain" // the new domain is a subdomain of the site's domain or one of its hosts
	RelationParent     = "parent"    // the site's domain is a subdomain of the new domain
	RelationSibling    = "sibling"   // both share the registrable domain (shop.example.com, blog.example.com)
	RelationSameDomain = "same"      // the new domain already is the site's domain or one of its allowed hosts
)

// RelatedSite finds the site in list that domain (normalised) belongs with, for the "same user journey?" question
// when a site is added: an exact host first, then the closest subdomain or parent
// relation, then a shared registrable domain (public suffix list). Groups are skipped. ok is false when none.
func RelatedSite(domain string, list []Site) (site Site, relation string, ok bool) {
	domain = strings.TrimPrefix(domain, "www.")
	reg := RegistrableDomain(domain)
	rank := map[string]int{RelationSameDomain: 4, RelationSubdomain: 3, RelationParent: 2, RelationSibling: 1}
	best, bestLen := 0, 0
	for _, s := range list {
		if s.Kind == KindGroup {
			continue
		}
		hosts := []string{s.Domain}
		if s.Privacy != nil {
			hosts = append(hosts, s.Privacy.AllowedHosts...)
		}
		for _, h := range hosts {
			h = strings.TrimPrefix(h, "www.")
			rel := ""
			switch {
			case h == domain:
				rel = RelationSameDomain
			case strings.HasSuffix(domain, "."+h):
				rel = RelationSubdomain
			case strings.HasSuffix(h, "."+domain):
				rel = RelationParent
			case reg != "" && RegistrableDomain(h) == reg:
				rel = RelationSibling
			}
			if r := rank[rel]; r > best || r == best && r > 0 && len(h) > bestLen {
				site, relation, ok, best, bestLen = s, rel, true, r, len(h)
			}
		}
	}
	return site, relation, ok
}
