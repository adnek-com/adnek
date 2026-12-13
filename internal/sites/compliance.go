package sites

import "slices"

// PresetCustom is reported when a site's settings match no compliance preset.
const PresetCustom = "custom"

// PresetSettings are the privacy settings a compliance preset fixes. Lists (exclusions, hosts) are never touched.
type PresetSettings struct {
	RetentionMonths int    `json:"retention_months"`
	RespectDNT      bool   `json:"respect_dnt"`
	StoreIPNone     bool   `json:"store_ip_none"`
	ConsentMode     string `json:"consent_mode" enum:"optional,cookieless,required"`
	LocationDetail  string `json:"location_detail" enum:"city,region,country"`
	// Absent (nil): the preset leaves the switch as it is.
	UserIDEnabled *bool `json:"user_id_enabled,omitempty" doc:"Absent: the preset leaves it as it is."`
	CrossDomain   *bool `json:"cross_domain_linking,omitempty" doc:"Absent: the preset leaves it as it is."`
}

var off = new(bool)

// CompliancePreset is a named set of privacy settings (docs/privacy-and-compliance.md). Presets are not stored: a site "has"
// the preset whose settings equal its own (Privacy.Preset), so a manual change afterwards makes it custom.
type CompliancePreset struct {
	ID         string         `json:"id" enum:"standard,cnil,strict_eu"`
	Name       string         `json:"name"`
	Summary    string         `json:"summary"`
	Guarantees []string       `json:"guarantees" nullable:"false" doc:"What adnek enforces for the site with this preset."`
	Caveats    []string       `json:"caveats" nullable:"false" doc:"What stays the site owner's job. Not legal advice."`
	Settings   PresetSettings `json:"settings"`
}

// CompliancePresets lists the presets in display order. The texts are the short form of docs/privacy-and-compliance.md.
var CompliancePresets = []CompliancePreset{
	{
		ID: "standard", Name: "Standard", Summary: "Cookieless counting; visitors who consent are recognised across days.",
		Guarantees: []string{"No cookies before consent; IP addresses anonymised before processing",
			"Do Not Track and Global Privacy Control honored", "Data deleted after 25 months"},
		Caveats:  []string{"Persistent visitor ids need consent: call adnek('setConsent', true) only after the visitor agreed"},
		Settings: PresetSettings{RetentionMonths: 25, RespectDNT: true, ConsentMode: ConsentOptional, LocationDetail: LocationCity},
	},
	{
		ID: "cnil", Name: "CNIL exemption", Summary: "Consent-exempt audience measurement as described by the French CNIL.",
		Guarantees: []string{"Never a persistent visitor id: every visit is counted cookieless, consent is ignored",
			"No user ids and no cross-domain linking", "IP addresses anonymised; location no finer than city",
			"Data deleted after 25 months"},
		Caveats: []string{"Use the snippet from Settings › Tracking: its data-cookieless attribute keeps the browser from storing an id",
			"Tell visitors in your privacy policy and offer the opt-out", "Don't share the data with third parties or combine it with other processing",
			"Use the statistics for audience measurement only"},
		Settings: PresetSettings{RetentionMonths: 25, RespectDNT: true, ConsentMode: ConsentCookieless, LocationDetail: LocationCity,
			UserIDEnabled: off, CrossDomain: off},
	},
	{
		ID: "strict_eu", Name: "Strict EU", Summary: "As little data as possible; anything beyond cookieless counts needs consent.",
		Guarantees: []string{"Cookieless counting only, unless the visitor consents", "No user ids and no cross-domain linking",
			"Location stored as country only", "Data deleted after 6 months"},
		Caveats: []string{"Persistent visitor ids still need consent from your banner", "Region and city reports stay empty"},
		Settings: PresetSettings{RetentionMonths: 6, RespectDNT: true, ConsentMode: ConsentOptional, LocationDetail: LocationCountry,
			UserIDEnabled: off, CrossDomain: off},
	},
}

// PresetByID returns the preset with id.
func PresetByID(id string) (CompliancePreset, bool) {
	i := slices.IndexFunc(CompliancePresets, func(p CompliancePreset) bool { return p.ID == id })
	if i < 0 {
		return CompliancePreset{}, false
	}
	return CompliancePresets[i], true
}

// ApplyPreset sets the settings the preset fixes and leaves the rest.
func (p *Privacy) ApplyPreset(c CompliancePreset) {
	s := c.Settings
	p.RetentionMonths, p.RespectDNT, p.StoreIPNone, p.ConsentMode, p.LocationDetail =
		s.RetentionMonths, s.RespectDNT, s.StoreIPNone, s.ConsentMode, s.LocationDetail
	if s.UserIDEnabled != nil {
		p.UserIDEnabled = *s.UserIDEnabled
	}
	if s.CrossDomain != nil {
		p.CrossDomain = *s.CrossDomain
	}
}

// Has reports whether p has every setting the preset fixes.
func (c CompliancePreset) Has(p Privacy) bool {
	s := c.Settings
	return p.RetentionMonths == s.RetentionMonths && p.RespectDNT == s.RespectDNT && p.StoreIPNone == s.StoreIPNone &&
		p.ConsentMode == s.ConsentMode && p.LocationDetail == s.LocationDetail &&
		(s.UserIDEnabled == nil || p.UserIDEnabled == *s.UserIDEnabled) && (s.CrossDomain == nil || p.CrossDomain == *s.CrossDomain)
}

// Preset returns the id of the strictest preset p has (the list is in ascending strictness), else PresetCustom.
func (p Privacy) Preset() string {
	for _, c := range slices.Backward(CompliancePresets) {
		if c.Has(p) {
			return c.ID
		}
	}
	return PresetCustom
}

// HeatmapsNeedConsent reports whether heatmap data of a site with privacy settings p may only be sent with the
// visitor's consent: in consent mode required, and with the Strict EU preset (anything beyond cookieless counts needs
// consent). Heatmaps never carry an id, so the other modes collect them without consent (docs/tracking/heatmaps.md).
func HeatmapsNeedConsent(p Privacy) bool {
	strict, _ := PresetByID("strict_eu")
	return p.ConsentMode == ConsentRequired || strict.Has(p)
}
