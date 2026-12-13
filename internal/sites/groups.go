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

// Cross-site funnel limits (mirrored by CHECK constraints in the group_funnels table, migration 00045).
const (
	MaxGroupFunnelPath    = 1024
	DefaultGroupFunnelWin = 7  // days
	MaxGroupFunnelWin     = 30 // days
)

// GroupFunnelStep is one step of a cross-site funnel: a pageview on a member site, optionally under a path prefix,
// or a goal of that member.
type GroupFunnelStep struct {
	SiteID uint32 `json:"site_id" doc:"The member site of the step." jsonschema:"Member site id of the step (from list_site_groups)."`
	Path   string `json:"path,omitempty" maxLength:"1024" doc:"Optional: a pageview whose path starts with this, e.g. /blog/. Empty: any pageview on the site." jsonschema:"Optional path prefix, e.g. /blog/; empty = any pageview on the site."`
	GoalID int64  `json:"goal_id,omitempty" doc:"Optional instead of path: a conversion of this goal of the site." jsonschema:"Optional instead of path: a goal id of that site (list_goals)."`
	Label  string `json:"label,omitempty" maxLength:"100" doc:"Optional display name of the step." jsonschema:"Optional display name of the step."`
}

// GroupFunnel is a saved cross-site funnel of a site group. It counts people (visitor ids joined across the
// members) and stores no data: it is evaluated at query time.
type GroupFunnel struct {
	ID         int64             `json:"id"`
	OrgID      uint32            `json:"-"`
	GroupID    uint32            `json:"group_id"`
	Name       string            `json:"name" doc:"Display name, unique per group (1-100 characters)."`
	Steps      []GroupFunnelStep `json:"steps" nullable:"false" doc:"2-10 ordered steps."`
	WindowDays int               `json:"window_days" doc:"All steps must happen within this many days of the first (1-30)."`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}
