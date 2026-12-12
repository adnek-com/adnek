package sites

import (
	"errors"
	"slices"
	"time"
)

// Site groups: sites of one org that share visitor identity, opt-in per group.

// Group limits.
const (
	MinGroupSites = 2
	MaxGroupSites = 50
)

// Group errors of the store.
var (
	ErrGroupNotFound = errors.New("site group not found")
	// ErrGroupConflict: a site is already in another group, or the name is taken.
	ErrGroupConflict = errors.New("site group conflict")
	// ErrInvalidGroup: a member is no tracked site of the group's org.
	ErrInvalidGroup = errors.New("invalid site group")
)

// GroupSharing are the identity mechanisms a group turns on.
type GroupSharing struct {
	Cookieless bool `json:"cookieless" doc:"Cookieless visitor ids are derived per group instead of per site: the same network and browser on the same day are one visitor across the sites (an estimate). The day is that of the group's time zone: the zone of its member with the lowest site id."`
	Consented  bool `json:"consented" doc:"The cross-domain link parameter (adnek_xd) carries the consented visitor id between all domains of the group."`
	UserIDs    bool `json:"user_ids" doc:"User ids are pseudonymised per group instead of per site, so the same user id is one person on every member (sites that keep user ids only)."`
}

// Any reports whether at least one mechanism is on.
func (s GroupSharing) Any() bool { return s.Cookieless || s.Consented || s.UserIDs }

// Group is a site group.
type Group struct {
	ID      uint32       `json:"id"`
	OrgID   uint32       `json:"org_id"`
	Name    string       `json:"name"`
	Sharing GroupSharing `json:"sharing"`
	SiteIDs []uint32     `json:"site_ids" nullable:"false" doc:"Member sites; a site is in at most one group."`
	// ConfirmedAt and ConfirmedBy record the controller confirmation (same data controller under GDPR).
	ConfirmedAt time.Time `json:"controller_confirmed_at" doc:"When an admin last confirmed that the members belong to the same controller."`
	ConfirmedBy *int64    `json:"controller_confirmed_by" doc:"User id of that admin; null once the user is deleted."`
	CreatedAt   time.Time `json:"created_at"`
	// Hosts are the members' domains and allowed hosts: the snippet's data-cross-domain with consented sharing.
	Hosts []string `json:"hosts" nullable:"false" doc:"Domains and allowed hosts of the members. With consented sharing, every member's snippet lists them in data-cross-domain."`
}

// GroupIdentity is what the collector needs of a site's group (Site.Group): the group id and the mechanisms
// that apply to this site.
type GroupIdentity struct {
	ID uint32
	GroupSharing
	// Timezone is the group's zone, the one of its member with the lowest site id: shared cookieless ids rotate at
	// midnight there on every member.
	Timezone string
}

// GroupConflict returns the compliance preset that keeps a site with privacy p out of identity sharing (cnil or
// strict_eu), else "". The CNIL exemption forbids tracking a person across sites; Strict EU forbids linking.
func GroupConflict(p Privacy) string {
	switch id := p.Preset(); id {
	case "cnil", "strict_eu":
		return id
	}
	return ""
}

// AttachGroups sets Site.Group on the members of groups whose privacy allows it (GroupConflict); sites outside
// a group, members with a conflicting preset and groups without any mechanism keep Group nil, so their ids are
// computed exactly as without groups.
func AttachGroups(list []Site, groups []Group) {
	for _, g := range groups {
		if !g.Sharing.Any() {
			continue
		}
		id := &GroupIdentity{ID: g.ID, GroupSharing: g.Sharing}
		var first uint32
		for _, s := range list {
			if s.OrgID == g.OrgID && slices.Contains(g.SiteIDs, s.ID) && (first == 0 || s.ID < first) {
				first, id.Timezone = s.ID, s.Timezone
			}
		}
		for i := range list {
			if list[i].OrgID == g.OrgID && slices.Contains(g.SiteIDs, list[i].ID) && GroupConflict(list[i].PrivacySettings()) == "" {
				list[i].Group = id
			}
		}
	}
}
