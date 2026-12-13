package sites

import (
	"slices"
	"testing"
)

func TestFeatures(t *testing.T) {
	var s Site
	if err := s.ApplyPreset(PresetShop); err != nil || s.Kind != KindWebsite || !s.HasFeature(FeatureEcommerce) || !s.HasFeature(FeatureFunnels) || s.HasFeature(FeatureContent) {
		t.Fatalf("shop: %+v %v", s, err)
	}
	if err := s.SetFeature(FeatureEcommerce, false); err != nil || s.HasFeature(FeatureEcommerce) {
		t.Fatalf("ecommerce off: %+v %v", s, err)
	}
	if err := s.SetFeatures([]string{"insights", "behavior", "insights", "search"}); err != nil ||
		!slices.Equal(s.FeatureList(), []string{"behavior", "internal_search", "insights"}) {
		t.Fatalf("order, duplicates and the legacy search id: %v %v", s.FeatureList(), err)
	}
	if err := s.SetFeatures([]string{"gdpr"}); err == nil {
		t.Fatal("unknown feature accepted")
	}
	if err := s.ApplyPreset("website"); err == nil {
		t.Fatal("unknown preset accepted")
	}
	app := Site{Kind: KindApp}
	if err := app.ApplyPreset(""); err != nil || !slices.Equal(app.FeatureList(), AppFeatures) {
		t.Fatalf("app: %v %v", app.FeatureList(), err)
	}
	if err := app.ApplyPreset(PresetShop); err == nil {
		t.Fatal("preset accepted for an app")
	}
	fresh := Site{Name: "Blog", Domain: "blog.example"}
	if err := fresh.Normalize(); err != nil || fresh.Kind != KindWebsite || !slices.Equal(fresh.FeatureList(), Presets[PresetBlog]) {
		t.Fatalf("fresh: %+v %v", fresh, err)
	}
	// Error tracking: on for web apps (saas), off for the other presets, apps and groups (apps have App › Crashes).
	var saas Site
	if err := saas.ApplyPreset(PresetSaaS); err != nil || !saas.HasFeature(FeatureErrors) {
		t.Fatalf("saas: %v %v", saas.FeatureList(), err)
	}
	for _, p := range []string{PresetBlog, PresetShop, PresetLanding} {
		if slices.Contains(Presets[p], FeatureErrors) {
			t.Errorf("preset %s switches errors on", p)
		}
	}
	if slices.Contains(AppFeatures, FeatureErrors) || slices.Contains(GroupFeatures, FeatureErrors) {
		t.Error("errors on for new apps or groups")
	}
	if err := saas.SetFeature(FeatureErrors, false); err != nil || saas.HasFeature(FeatureErrors) {
		t.Errorf("errors off: %v %v", saas.FeatureList(), err)
	}
	if bad := (Site{Name: "X", Domain: "x.example", Kind: "shop"}); bad.Normalize() == nil {
		t.Fatal("unknown kind accepted")
	}
	for profile, want := range map[string][2]string{"website": {KindWebsite, PresetBlog}, "shop": {KindWebsite, PresetShop}, "app": {KindApp, ""}} {
		if k, p, ok := LegacyProfile(profile); !ok || k != want[0] || p != want[1] {
			t.Errorf("legacy profile %s: %s %s %v", profile, k, p, ok)
		}
	}
	if _, _, ok := LegacyProfile("group"); ok {
		t.Error("legacy profile group accepted")
	}
}
func TestRelatedSite(t *testing.T) {
	list := []Site{
		{ID: 1, Domain: "example.com", Privacy: &Privacy{AllowedHosts: []string{"example.net"}}},
		{ID: 2, Domain: "blog.example.com"},
		{ID: 3, Domain: "shop.co.uk"},
		{ID: 4, Domain: "agg", Kind: KindGroup},
	}
	for _, c := range []struct {
		domain   string
		site     uint32
		relation string
	}{
		{"www.example.com", 1, RelationSameDomain},
		{"example.net", 1, RelationSameDomain},
		{"docs.example.com", 1, RelationSubdomain},
		{"a.blog.example.com", 2, RelationSubdomain}, // the most specific host wins
		{"help.shop.co.uk", 3, RelationSubdomain},
		{"other.co.uk", 0, ""}, // a public suffix is not a shared registrable domain
		{"unrelated.org", 0, ""},
	} {
		s, rel, ok := RelatedSite(c.domain, list)
		if s.ID != c.site || rel != c.relation || ok != (c.site != 0) {
			t.Errorf("%s: site %d %q, want %d %q", c.domain, s.ID, rel, c.site, c.relation)
		}
	}
	if s, rel, _ := RelatedSite("example.com", []Site{{ID: 7, Domain: "app.example.com"}}); s.ID != 7 || rel != RelationParent {
		t.Errorf("parent: %d %q", s.ID, rel)
	}
	if s, rel, _ := RelatedSite("app.example.com", []Site{{ID: 8, Domain: "www.example.com"}, {ID: 9, Domain: "shop.example.com"}}); s.ID != 8 || rel != RelationSubdomain {
		t.Errorf("www site: %d %q", s.ID, rel) // www.example.com counts as example.com
	}
}
