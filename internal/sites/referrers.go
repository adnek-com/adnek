package sites

import "strings"

// Internal referrers (self-referrals): a visit whose referrer is a page of the site itself is not a referral.

// InternalReferrer reports whether the referrer host ref of a visit to site s is internal to s, so the visit counts
// as direct: ref is in s's referral exclusions, or it belongs to s. A host belongs to the org site with the most
// specific matching host among the domain, the tracking host and the allowed hosts of org's sites (each with its
// subdomains; "www." is ignored), the same rule as the site network (semantic/network.go); a host that matches no
// site belongs to s when it is under the registrable domain of s's domain (www, app and timer of example.com are one
// brand). A referrer of another site of the org is not internal: it keeps its referrer and so the own_websites
// channel. org lists the sites of s's organization; s may be among them.
func InternalReferrer(s Site, org []Site, ref string) bool {
	ref = refHost(ref)
	if ref == "" {
		return false
	}
	p := s.PrivacySettings()
	for _, h := range p.ReferralExclusions {
		if underHost(ref, refHost(h)) {
			return true
		}
	}
	owner, best := uint32(0), 0
	match := func(site Site) {
		hosts := []string{site.Domain, site.TrackingHost}
		if site.Privacy != nil {
			hosts = append(hosts, site.Privacy.AllowedHosts...)
		}
		for _, h := range hosts {
			h = refHost(h)
			// Longer wins; on a tie s wins (it is matched first).
			if h != "" && len(h) > best && underHost(ref, h) {
				owner, best = site.ID, len(h)
			}
		}
	}
	match(s)
	for _, o := range org {
		if o.ID != s.ID && o.Kind != KindGroup {
			match(o)
		}
	}
	if owner != 0 {
		return owner == s.ID
	}
	reg := RegistrableDomain(refHost(s.Domain))
	return reg != "" && underHost(ref, reg)
}

// refHost lowercases and strips a trailing dot and a leading "www.".
func refHost(h string) string {
	h = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
	return strings.TrimPrefix(h, "www.")
}

// underHost reports whether host is h or a subdomain of it.
func underHost(host, h string) bool {
	return host == h || strings.HasSuffix(host, "."+h)
}

// InternalReferrer reports whether the referrer host ref of a visit to site siteID of org orgID is internal
// (sites.InternalReferrer over the registry's sites). known is false when the registry does not know the site
// (created moments ago) or it belongs to another org; the caller then falls back to comparing page hosts.
func (r *Registry) InternalReferrer(orgID, siteID uint32, ref string) (internal, known bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.byID[siteID]
	if !ok || s.OrgID != orgID {
		return false, false
	}
	return InternalReferrer(s, r.byOrg[orgID], ref), true
}
