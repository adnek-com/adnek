package sites

import (
	"fmt"
	"slices"
	"strings"
)

// Feature modules: optional report areas a site switches on or off. Core reports (Overview,
// Realtime, Pages, Sources, Locations, Devices, Events, Goals, Explorer, export, privacy and GDPR tools) are never
// modules. Switching a module off hides its reports and navigation and changes the generated snippet; collection and
// the API are unaffected, so switching it on again shows the history.
const (
	ModuleEcommerce   = "ecommerce"
	ModuleFunnels     = "funnels"
	ModuleBehavior    = "behavior"    // Transitions, Engagement; the tracker's engagement heartbeat
	ModulePerformance = "performance" // Web Vitals (data-vitals)
	ModuleSearch      = "search"      // site search
	ModuleContent     = "content"     // content tracking (data-content)
	ModuleInsights    = "insights"
	ModuleApp         = "app" // App reports: versions, installs and updates, crashes (docs/tracking/mobile-apps.md)
)

// Modules lists every module in display order.
var Modules = []string{ModuleEcommerce, ModuleFunnels, ModuleBehavior, ModulePerformance, ModuleSearch, ModuleContent, ModuleInsights, ModuleApp}

// Site profiles: chosen when a site is created; they seed its modules and the initial navigation state.
const (
	ProfileWebsite = "website"
	ProfileShop    = "shop"
	ProfileSaaS    = "saas"
	ProfileLanding = "landing"
	// ProfileApp is a mobile or desktop app: its domain and hosts are app ids (bundle id, package name).
	ProfileApp = "app"
)

// Profiles maps each profile to the modules it switches on. Website is the default.
var Profiles = map[string][]string{
	ProfileWebsite: {ModuleBehavior, ModuleSearch, ModuleInsights},
	ProfileShop:    {ModuleEcommerce, ModuleFunnels, ModuleBehavior, ModulePerformance, ModuleSearch, ModuleInsights},
	ProfileSaaS:    {ModuleFunnels, ModuleBehavior, ModulePerformance, ModuleSearch, ModuleInsights},
	ProfileLanding: {ModuleFunnels, ModuleBehavior, ModuleSearch, ModuleInsights},
	ProfileApp:     {ModuleFunnels, ModuleBehavior, ModuleSearch, ModuleInsights, ModuleApp},
}

// ModuleList returns s's modules in display order.
func (s Site) ModuleList() []string {
	out := []string{}
	for _, m := range strings.Split(s.Modules, ",") {
		if m != "" {
			out = append(out, m)
		}
	}
	return out
}

// HasModule reports whether module m is on for s.
func (s Site) HasModule(m string) bool { return slices.Contains(s.ModuleList(), m) }

// SetModules validates list (unknown ids are an ErrInvalidSite error, duplicates are dropped), stores it in display
// order and keeps EcommerceEnabled in step.
func (s *Site) SetModules(list []string) error {
	on := map[string]bool{}
	for _, m := range list {
		if !slices.Contains(Modules, m) {
			return fmt.Errorf("%w: unknown module %q (one of %s)", ErrInvalidSite, m, strings.Join(Modules, ", "))
		}
		on[m] = true
	}
	var keep []string
	for _, m := range Modules {
		if on[m] {
			keep = append(keep, m)
		}
	}
	s.Modules, s.EcommerceEnabled = strings.Join(keep, ","), on[ModuleEcommerce]
	return nil
}

// SetModule switches one module on or off.
func (s *Site) SetModule(m string, on bool) error {
	list := slices.DeleteFunc(s.ModuleList(), func(x string) bool { return x == m })
	if on {
		list = append(list, m)
	}
	return s.SetModules(list)
}

// ApplyProfile sets the profile and the modules it seeds ("" = website).
func (s *Site) ApplyProfile(profile string) error {
	if profile == "" {
		profile = ProfileWebsite
	}
	mods, ok := Profiles[profile]
	if !ok {
		return fmt.Errorf("%w: unknown profile %q (website, shop, saas, landing or app)", ErrInvalidSite, profile)
	}
	s.Profile = profile
	return s.SetModules(mods)
}

// normalizeModules gives a site without a profile the website profile (and its modules when it has none), rejects
// unknown profiles and modules, and keeps EcommerceEnabled in step with the modules.
func (s *Site) normalizeModules() error {
	if s.Profile == "" {
		if s.Modules == "" && !s.EcommerceEnabled {
			return s.ApplyProfile(ProfileWebsite)
		}
		s.Profile = ProfileWebsite
	}
	if _, ok := Profiles[s.Profile]; !ok {
		return fmt.Errorf("%w: unknown profile %q (website, shop, saas, landing or app)", ErrInvalidSite, s.Profile)
	}
	list := s.ModuleList()
	if s.EcommerceEnabled && !slices.Contains(list, ModuleEcommerce) {
		list = append(list, ModuleEcommerce)
	}
	return s.SetModules(list)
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
// relation, then a shared registrable domain (public suffix list). Roll-ups are skipped. ok is false when none.
func RelatedSite(domain string, list []Site) (site Site, relation string, ok bool) {
	domain = strings.TrimPrefix(domain, "www.")
	reg := RegistrableDomain(domain)
	rank := map[string]int{RelationSameDomain: 4, RelationSubdomain: 3, RelationParent: 2, RelationSibling: 1}
	best, bestLen := 0, 0
	for _, s := range list {
		if s.Rollup {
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
