package sites

import (
	"context"
	"errors"
	"time"
)

// Groups (kind group) and cross-site visitors.
//
// A group is a saved set of websites and apps reported together (group_sites); every organization with two or more
// websites and apps also has the automatic group "All websites and apps" (Site.All, created with the second), whose
// members are every website and app of the org, resolved at query time. Cross-site visitors is one organization setting: the websites and apps that are included
// (Site.CrossSite) share visitor identity through the mechanisms that are on. A group counts people across its
// members only through those shared ids; it never re-identifies anyone itself.

// Group member limits (the semantic layer queries at most 100 sites at once).
const (
	MinGroupSites = 2
	MaxGroupSites = 100
)

// ErrInvalidGroup means a group's members are not 2-100 websites and apps of its org, or the group is the automatic
// one (not editable).
var ErrInvalidGroup = errors.New("invalid group")

// AllGroupName is the stored name of the automatic group; the UI shows its own localized name (Site.All).
const AllGroupName = "All websites and apps"

// CrossSiteVisitors are the identity mechanisms an organization turns on for its included websites and apps.
type CrossSiteVisitors struct {
	Cookieless bool `json:"cookieless" doc:"Cookieless visitor ids are derived per organization instead of per website or app: the same network and browser on the same day are one visitor across the included websites and apps (an estimate). The day is that of the zone of the included website or app with the lowest site id."`
	Consented  bool `json:"consented" doc:"The cross-domain link parameter (adnek_xd) carries the consented visitor id between all domains of the included websites."`
	UserIDs    bool `json:"user_ids" doc:"User ids are pseudonymised per organization instead of per website or app, so the same user id is one person on every included website and app (those that keep user ids only)."`
}

// Any reports whether at least one mechanism is on.
func (v CrossSiteVisitors) Any() bool { return v.Cookieless || v.Consented || v.UserIDs }

// Widens reports whether v turns on a mechanism that old has off (needs a new controller confirmation).
func (v CrossSiteVisitors) Widens(old CrossSiteVisitors) bool {
	return v.Cookieless && !old.Cookieless || v.Consented && !old.Consented || v.UserIDs && !old.UserIDs
}

// OrgCrossSite is an organization's cross-site visitors setting with its controller confirmation.
type OrgCrossSite struct {
	CrossSiteVisitors
	// ConfirmedAt and ConfirmedBy record the last confirmation that the org's websites and apps belong to one data
	// controller (GDPR); nil before the first.
	ConfirmedAt *time.Time
	ConfirmedBy *int64
}

// CrossSiteIdentity is what the collector needs of a site that shares visitor identity (Site.Identity).
type CrossSiteIdentity struct {
	OrgID uint32
	CrossSiteVisitors
	// Timezone is the zone of the org's included website or app with the lowest site id: shared cookieless ids
	// rotate at midnight there on every included site (organizations have no zone of their own).
	Timezone string
}

// CrossSiteConflict returns the compliance preset that keeps a site with privacy p out of identity sharing (cnil or
// strict_eu), else "". The CNIL exemption forbids tracking a person across sites; Strict EU forbids linking.
func CrossSiteConflict(p Privacy) string {
	switch id := p.Preset(); id {
	case "cnil", "strict_eu":
		return id
	}
	return ""
}

// AttachCrossSite sets Site.Identity on the websites and apps of list that share visitor identity: their org has a
// mechanism on (orgs), they are included (Site.CrossSite) and their privacy allows it (CrossSiteConflict). Every
// other site keeps Identity nil, so its ids are computed exactly as without the setting.
func AttachCrossSite(list []Site, orgs map[uint32]CrossSiteVisitors) {
	ids := map[uint32]*CrossSiteIdentity{}
	first := map[uint32]uint32{}
	for _, s := range list {
		v := orgs[s.OrgID]
		if !v.Any() || !s.CrossSite || s.Kind == KindGroup {
			continue
		}
		id := ids[s.OrgID]
		if id == nil {
			id = &CrossSiteIdentity{OrgID: s.OrgID, CrossSiteVisitors: v}
			ids[s.OrgID] = id
		}
		if f, ok := first[s.OrgID]; !ok || s.ID < f {
			first[s.OrgID], id.Timezone = s.ID, s.Timezone
		}
	}
	for i := range list {
		s := &list[i]
		if id := ids[s.OrgID]; id != nil && s.CrossSite && s.Kind != KindGroup && CrossSiteConflict(s.PrivacySettings()) == "" {
			s.Identity = id
		}
	}
}

// ErrGroupMemberDenied: the caller may read a group but not every one of its websites and apps.
var ErrGroupMemberDenied = errors.New("this group includes websites or apps you cannot read; ask an admin for access to all of them")

// ExpandGroups replaces the groups in list by their member sites (deduplicated, in order) and reports whether it
// expanded any. check authorizes each member; a group with any member the caller may not read is ErrGroupMemberDenied
// (never a silently partial number).
func ExpandGroups(ctx context.Context, groups interface {
	GroupsByIDs(ctx context.Context, ids []uint32) (map[uint32][]uint32, error)
}, store interface {
	SitesByIDs(ctx context.Context, ids []uint32) ([]Site, error)
}, list []Site, check func(Site) bool) ([]Site, bool, error) {
	if groups == nil || len(list) == 0 {
		return list, false, nil
	}
	ids := make([]uint32, len(list))
	for i, s := range list {
		ids[i] = s.ID
	}
	byGroup, err := groups.GroupsByIDs(ctx, ids)
	if err != nil || len(byGroup) == 0 {
		return list, false, err
	}
	out := make([]Site, 0, len(list))
	seen := map[uint32]bool{}
	add := func(s Site) {
		if !seen[s.ID] {
			seen[s.ID] = true
			out = append(out, s)
		}
	}
	for _, s := range list {
		memberIDs, isGroup := byGroup[s.ID]
		if !isGroup {
			add(s)
			continue
		}
		members, err := store.SitesByIDs(ctx, memberIDs)
		if err != nil {
			return nil, false, err
		}
		if len(members) == 0 {
			return nil, false, ErrGroupMemberDenied
		}
		for _, m := range members {
			if m.OrgID != s.OrgID || !check(m) {
				return nil, false, ErrGroupMemberDenied
			}
			add(m)
		}
	}
	return out, true, nil
}
