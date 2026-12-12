package sites

import (
	"slices"
	"testing"
)

func TestModules(t *testing.T) {
	var s Site
	if err := s.ApplyProfile(ProfileShop); err != nil || !s.EcommerceEnabled || !s.HasModule(ModuleFunnels) || s.HasModule(ModuleContent) {
		t.Fatalf("shop: %+v %v", s, err)
	}
	if err := s.SetModule(ModuleEcommerce, false); err != nil || s.EcommerceEnabled || s.HasModule(ModuleEcommerce) {
		t.Fatalf("ecommerce off: %+v %v", s, err)
	}
	if err := s.SetModules([]string{"insights", "behavior", "insights"}); err != nil ||
		!slices.Equal(s.ModuleList(), []string{"behavior", "insights"}) {
		t.Fatalf("order and duplicates: %v %v", s.ModuleList(), err)
	}
	if err := s.SetModules([]string{"gdpr"}); err == nil {
		t.Fatal("unknown module accepted")
	}
	if err := s.ApplyProfile("blog"); err == nil {
		t.Fatal("unknown profile accepted")
	}
	// A legacy site (no profile, ecommerce flag only) normalises to website + ecommerce.
	legacy := Site{Name: "Shop", Domain: "shop.example", EcommerceEnabled: true}
	if err := legacy.Normalize(); err != nil || legacy.Profile != ProfileWebsite || !legacy.HasModule(ModuleEcommerce) {
		t.Fatalf("legacy: %+v %v", legacy, err)
	}
	fresh := Site{Name: "Blog", Domain: "blog.example"}
	if err := fresh.Normalize(); err != nil || !slices.Equal(fresh.ModuleList(), Profiles[ProfileWebsite]) {
		t.Fatalf("fresh: %v %v", fresh.ModuleList(), err)
	}
}

func TestRelatedSite(t *testing.T) {
	list := []Site{
		{ID: 1, Domain: "example.com", Privacy: &Privacy{AllowedHosts: []string{"example.net"}}},
		{ID: 2, Domain: "blog.example.com"},
		{ID: 3, Domain: "shop.co.uk"},
		{ID: 4, Domain: "agg", Rollup: true},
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
