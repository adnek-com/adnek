package authz

import (
	"errors"
	"slices"
	"testing"
)

func TestRestrictionsValidate(t *testing.T) {
	r := Restrictions{Toolsets: []string{"reporting", "insights", "reporting"}, DenyClasses: []string{"commerce", "commerce"},
		WriteMode: WritePropose, MaxRangeDays: 90, Limits: Limits{PerMin: 10}}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Toolsets, []string{"insights", "reporting"}) || !slices.Equal(r.DenyClasses, []string{"commerce"}) {
		t.Errorf("not deduplicated: %+v", r)
	}
	for name, bad := range map[string]Restrictions{
		"toolset":         {Toolsets: []string{"admin"}},
		"class":           {DenyClasses: []string{"aggregate"}},
		"write mode":      {WriteMode: "auto"},
		"range":           {MaxRangeDays: MaxRangeDays + 1},
		"negative range":  {MaxRangeDays: -1},
		"negative limits": {Limits: Limits{WritesPerHour: -1}},
	} {
		if err := bad.Validate(); !errors.Is(err, ErrInvalidRestrictions) {
			t.Errorf("%s: %v, want ErrInvalidRestrictions", name, err)
		}
	}
	if (Restrictions{}).Mode() != WriteDirect || (Restrictions{WriteMode: WriteRead}).Mode() != WriteRead {
		t.Error("Mode: empty must be direct")
	}
}

// TestDeniedClasses: over MCP the org's and the credential's denied classes add up; elsewhere none apply.
func TestDeniedClasses(t *testing.T) {
	p := Principal{Via: ViaMCP, Policies: map[uint32]OrgPolicy{1: {MCPDenyClasses: []string{"commerce", "visitor"}}},
		Cred: Credential{Restrictions: Restrictions{DenyClasses: []string{"error_text", "commerce"}}}}
	if got := p.DeniedClasses(1); !slices.Equal(got, []string{"commerce", "error_text", "visitor"}) {
		t.Errorf("DeniedClasses = %v", got)
	}
	p.Via = ""
	if got := p.DeniedClasses(1); got != nil {
		t.Errorf("REST and web UI: DeniedClasses = %v, want none", got)
	}
}
