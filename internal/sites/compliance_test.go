package sites

import "testing"

func TestPresets(t *testing.T) {
	p := DefaultPrivacy()
	if got := p.Preset(); got != "standard" {
		t.Fatalf("new site preset = %q, want standard", got)
	}
	p.UserIDEnabled = true // standard leaves user ids to the owner
	if got := p.Preset(); got != "standard" {
		t.Fatalf("standard + user ids = %q", got)
	}
	for _, c := range CompliancePresets {
		q := p
		q.ApplyPreset(c)
		if err := q.Validate(); err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		if got := q.Preset(); got != c.ID {
			t.Errorf("after applying %s the preset reads %q", c.ID, got)
		}
		if c.ID != "standard" && (q.UserIDEnabled || q.CrossDomain) {
			t.Errorf("%s keeps user ids or cross-domain linking", c.ID)
		}
	}
	c, _ := PresetByID("strict_eu")
	p.ApplyPreset(c)
	p.RetentionMonths = 13 // a manual change afterwards
	if got := p.Preset(); got != PresetCustom {
		t.Fatalf("edited strict_eu = %q, want custom", got)
	}
}
