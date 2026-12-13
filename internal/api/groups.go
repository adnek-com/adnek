package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Site groups: opt-in groups of an org's sites that share visitor identity, and the
// person-level reports over them.

// GroupStore keeps site groups (Postgres 00032).
type GroupStore interface {
	ListGroups(ctx context.Context, orgID uint32) ([]sites.Group, error)
	GetGroup(ctx context.Context, orgID, id uint32) (sites.Group, error)
	CreateGroup(ctx context.Context, g sites.Group, userID int64) (uint32, error)
	UpdateGroup(ctx context.Context, g sites.Group, confirm bool, userID int64) error
	DeleteGroup(ctx context.Context, orgID, id uint32) error
}

// GroupMemberConflict is a member whose compliance preset keeps it out of identity sharing.
type GroupMemberConflict struct {
	SiteID uint32 `json:"site_id"`
	Preset string `json:"preset" enum:"cnil,strict_eu" doc:"The preset that forbids tracking a person across sites."`
}

// SiteGroup is a site group with its paused members.
type SiteGroup struct {
	sites.Group
	Conflicts []GroupMemberConflict `json:"conflicts" nullable:"false" doc:"Members paused because they use the CNIL exemption or Strict EU preset: identity is not shared for them until they use another preset."`
}

// SiteGroupFields are the fields of a new site group.
type SiteGroupFields struct {
	OrgID   uint32             `json:"org_id,omitempty" doc:"Organization of the group. Optional for users with one organization."`
	Name    string             `json:"name" minLength:"1" maxLength:"100"`
	SiteIDs []uint32           `json:"site_ids" minItems:"2" maxItems:"50" nullable:"false" doc:"Member sites (tracked sites of the organization, each in at most one group)."`
	Sharing sites.GroupSharing `json:"sharing" doc:"The identity mechanisms to turn on; at least one."`
	// ControllerConfirmed is the explicit confirmation the decision requires (docs/privacy-and-compliance.md §5).
	ControllerConfirmed bool `json:"controller_confirmed" doc:"Required: the caller confirms that these sites belong to the same controller (the data controller under GDPR)."`
}

// SiteGroupPatch changes some fields of a site group.
type SiteGroupPatch struct {
	Name                *string             `json:"name,omitempty" minLength:"1" maxLength:"100"`
	SiteIDs             *[]uint32           `json:"site_ids,omitempty" minItems:"2" maxItems:"50"`
	Sharing             *sites.GroupSharing `json:"sharing,omitempty"`
	ControllerConfirmed bool                `json:"controller_confirmed,omitempty" doc:"Required when adding a site or turning a mechanism on: the members belong to the same controller."`
}

// SiteGroupInput addresses a site group.
type SiteGroupInput struct {
	ID uint32 `path:"groupId" doc:"Site group id"`
}

// SiteGroupCreateInput is the request of createSiteGroup.
type SiteGroupCreateInput struct{ Body SiteGroupFields }

// SiteGroupPatchInput is the request of updateSiteGroup.
type SiteGroupPatchInput struct {
	SiteGroupInput
	Body SiteGroupPatch
}

// SiteGroupOutput is the response of a single site group.
type SiteGroupOutput struct{ Body SiteGroup }

// SiteGroupsInput is the request of listSiteGroups.
type SiteGroupsInput struct {
	OrgID uint32 `query:"org_id" doc:"Organization; optional with one organization."`
}

// SiteGroupsOutput is the response of listSiteGroups.
type SiteGroupsOutput struct {
	Body struct {
		Groups []SiteGroup `json:"groups" nullable:"false"`
	}
}

// GroupJourneysInput is the request of getSiteGroupJourneys.
type GroupJourneysInput struct {
	SiteGroupInput
	From       string `query:"from" doc:"First day, YYYY-MM-DD, inclusive (required)."`
	To         string `query:"to" doc:"Last day, YYYY-MM-DD, inclusive (required). Max range 92 days."`
	Timezone   string `query:"timezone" doc:"IANA time zone of the day boundaries; default UTC."`
	WindowDays int    `query:"window_days" doc:"Assisted conversions: days before a conversion that count; default 7, 1-30."`
}

// GroupJourneysOutput is the response of getSiteGroupJourneys.
type GroupJourneysOutput struct {
	Body struct {
		*semantic.GroupJourneys
		Estimated bool `json:"estimated" doc:"True when cookieless ids are joined: people across sites are an estimate (same network and browser, same UTC day only)."`
	}
}

// GroupFunnelInput is the request of runSiteGroupFunnel.
type GroupFunnelInput struct {
	SiteGroupInput
	Body semantic.GroupFunnelQuery
}

// GroupFunnelOutput is the response of runSiteGroupFunnel.
type GroupFunnelOutput struct{ Body *semantic.GroupFunnelResult }

const siteGroupsDescription = "A site group makes several sites of one organization share visitor identity, so journeys across them " +
	"become visible. Opt-in per group by an org admin with the confirmation that the sites belong to " +
	"the same controller; a site is in at most one group; not available for sites with the CNIL exemption or Strict EU preset. " +
	"Mechanisms: cookieless (shared daily visitor hash, an estimate), consented (cross-domain link parameter across the group's " +
	"domains) and user_ids (user ids hashed per group). Data stored before a site joined keeps its site-scoped ids."

func registerSiteGroups(api huma.API, h *handlers) {
	o := h.o
	need := func() error {
		if o.SiteGroups == nil {
			return huma.Error503ServiceUnavailable("site groups are not available")
		}
		return nil
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "listSiteGroups", Method: http.MethodGet, Path: "/api/v1/site-groups",
		Summary: "List site groups", Description: "Groups of the organization whose members you can all read (admins see every group). " + siteGroupsDescription,
		Tags: []string{"sites"},
	}, string(authz.SitesRead), false), func(ctx context.Context, in *SiteGroupsInput) (*SiteGroupsOutput, error) {
		p, err := principal(ctx)
		if err != nil {
			return nil, err
		}
		if err := need(); err != nil {
			return nil, err
		}
		orgID, err := oneOrg(p, in.OrgID)
		if err != nil {
			return nil, err
		}
		if _, err := h.require(ctx, authz.OrgRead, authz.Org(orgID)); err != nil {
			return nil, err
		}
		list, err := o.SiteGroups.ListGroups(ctx, orgID)
		if err != nil {
			slog.ErrorContext(ctx, "list site groups", "err", err)
			return nil, huma.Error500InternalServerError("could not list site groups")
		}
		admin := authz.Decide(p, authz.OrgManage, authz.Org(orgID)).Allowed()
		out := &SiteGroupsOutput{}
		out.Body.Groups = []SiteGroup{}
		for _, g := range list {
			if admin || h.readsAll(ctx, p, g.SiteIDs) {
				out.Body.Groups = append(out.Body.Groups, h.siteGroup(ctx, g))
			}
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getSiteGroup", Method: http.MethodGet, Path: "/api/v1/site-groups/{groupId}",
		Summary: "Get a site group", Description: "Needs sites:read on every member, or org:manage. " + siteGroupsDescription,
		Tags: []string{"sites"},
	}, string(authz.SitesRead), false), func(ctx context.Context, in *SiteGroupInput) (*SiteGroupOutput, error) {
		p, g, err := h.findGroup(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if !authz.Decide(p, authz.OrgManage, authz.Org(g.OrgID)).Allowed() && !h.readsAll(ctx, p, g.SiteIDs) {
			return nil, errNotFound("site group")
		}
		return &SiteGroupOutput{Body: h.siteGroup(ctx, g)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createSiteGroup", Method: http.MethodPost, Path: "/api/v1/site-groups", DefaultStatus: http.StatusCreated,
		Summary: "Create a site group", Description: "Needs org:manage and sites:manage on every member, and controller_confirmed. Audited. " + siteGroupsDescription,
		Tags: []string{"sites"},
	}, string(authz.OrgManage), true), func(ctx context.Context, in *SiteGroupCreateInput) (*SiteGroupOutput, error) {
		p, err := principal(ctx)
		if err != nil {
			return nil, err
		}
		if err := need(); err != nil {
			return nil, err
		}
		b := in.Body
		orgID, err := oneOrg(p, b.OrgID)
		if err != nil {
			return nil, err
		}
		if _, err := h.require(ctx, authz.OrgManage, authz.Org(orgID)); err != nil {
			return nil, err
		}
		if !b.ControllerConfirmed {
			return nil, huma.Error422UnprocessableEntity("confirm that these sites belong to the same controller (controller_confirmed)")
		}
		g := sites.Group{OrgID: orgID, Name: strings.TrimSpace(b.Name), SiteIDs: slices.Compact(slices.Sorted(slices.Values(b.SiteIDs))), Sharing: b.Sharing}
		if err := h.checkGroup(ctx, p, g); err != nil {
			return nil, err
		}
		id, err := o.SiteGroups.CreateGroup(ctx, g, p.UserID)
		if err != nil {
			return nil, groupError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: orgID, Action: "site_group.created", TargetType: "site_group", TargetID: fmt.Sprint(id),
			Details: groupDetails(g, true)})
		return h.groupOutput(ctx, orgID, id)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateSiteGroup", Method: http.MethodPatch, Path: "/api/v1/site-groups/{groupId}",
		Summary: "Change a site group", Description: "Omitted fields stay. Needs org:manage and sites:manage on every member; adding a " +
			"site or turning a mechanism on needs controller_confirmed again. Audited. " + siteGroupsDescription,
		Tags: []string{"sites"},
	}, string(authz.OrgManage), true), func(ctx context.Context, in *SiteGroupPatchInput) (*SiteGroupOutput, error) {
		p, g, err := h.findGroup(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if _, err := h.require(ctx, authz.OrgManage, authz.Org(g.OrgID)); err != nil {
			return nil, err
		}
		before := g
		b := in.Body
		set(&g.Name, b.Name)
		set(&g.Sharing, b.Sharing)
		if b.SiteIDs != nil {
			g.SiteIDs = slices.Compact(slices.Sorted(slices.Values(*b.SiteIDs)))
		}
		g.Name = strings.TrimSpace(g.Name)
		widened := slices.ContainsFunc(g.SiteIDs, func(id uint32) bool { return !slices.Contains(before.SiteIDs, id) }) ||
			(g.Sharing.Cookieless && !before.Sharing.Cookieless) || (g.Sharing.Consented && !before.Sharing.Consented) ||
			(g.Sharing.UserIDs && !before.Sharing.UserIDs)
		if widened && !b.ControllerConfirmed {
			return nil, huma.Error422UnprocessableEntity("adding a site or turning a mechanism on needs the confirmation that the sites belong to the same controller (controller_confirmed)")
		}
		if err := h.checkGroup(ctx, p, g); err != nil {
			return nil, err
		}
		if err := o.SiteGroups.UpdateGroup(ctx, g, b.ControllerConfirmed, p.UserID); err != nil {
			return nil, groupError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: g.OrgID, Action: "site_group.updated", TargetType: "site_group", TargetID: fmt.Sprint(g.ID),
			Details: groupDetails(g, b.ControllerConfirmed)})
		return h.groupOutput(ctx, g.OrgID, g.ID)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteSiteGroup", Method: http.MethodDelete, Path: "/api/v1/site-groups/{groupId}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete a site group", Description: "The sites stop sharing identity within the registry refresh interval; stored data keeps its ids. " +
			"Needs org:manage. Audited.",
		Tags: []string{"sites"},
	}, string(authz.OrgManage), true), func(ctx context.Context, in *SiteGroupInput) (*struct{}, error) {
		_, g, err := h.findGroup(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if _, err := h.require(ctx, authz.OrgManage, authz.Org(g.OrgID)); err != nil {
			return nil, err
		}
		if err := o.SiteGroups.DeleteGroup(ctx, g.OrgID, g.ID); err != nil {
			return nil, groupError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: g.OrgID, Action: "site_group.deleted", TargetType: "site_group", TargetID: fmt.Sprint(g.ID),
			Details: map[string]any{"name": g.Name, "site_ids": g.SiteIDs}})
		if o.SitesChanged != nil {
			o.SitesChanged()
		}
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getSiteGroupJourneys", Method: http.MethodGet, Path: "/api/v1/site-groups/{groupId}/journeys",
		Summary: "Journeys across a site group's sites",
		Description: "People across the group (deduplicated) next to the sum of site visitors, flows of people between the sites " +
			"(consecutive visits) and assisted conversions (a converting visit on one site preceded by the same person's visit on another " +
			"within window_days). Needs stats:read on every member (else 403). Aggregates only. With cookieless sharing the figures are " +
			"estimates (estimated: true).",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *GroupJourneysInput) (*GroupJourneysOutput, error) {
		g, err := h.groupScope(ctx, in.ID, authz.StatsRead)
		if err != nil {
			return nil, err
		}
		if o.GroupJourneys == nil {
			return nil, huma.Error503ServiceUnavailable("journeys are not available")
		}
		res, err := o.GroupJourneys(ctx, g.OrgID, g.SiteIDs, semantic.JourneysQuery{From: in.From, To: in.To, Timezone: in.Timezone, WindowDays: in.WindowDays})
		if err != nil {
			return nil, queryError(ctx, err)
		}
		out := &GroupJourneysOutput{}
		out.Body.GroupJourneys, out.Body.Estimated = res, g.Sharing.Cookieless
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "runSiteGroupFunnel", Method: http.MethodPost, Path: "/api/v1/site-groups/{groupId}/funnel",
		Summary: "Cross-site funnel of a site group",
		Description: "People who did the steps in order within window_days, joined across the group's sites by visitor id. Each step " +
			"names a member site and optionally a path prefix or a goal of that site. Needs stats:read on every member (else 403).",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *GroupFunnelInput) (*GroupFunnelOutput, error) {
		g, err := h.groupScope(ctx, in.ID, authz.StatsRead)
		if err != nil {
			return nil, err
		}
		if o.GroupFunnel == nil {
			return nil, huma.Error503ServiceUnavailable("funnels are not available")
		}
		res, err := o.GroupFunnel(ctx, g.OrgID, g.SiteIDs, in.Body)
		if err != nil {
			return nil, queryError(ctx, err)
		}
		return &GroupFunnelOutput{Body: res}, nil
	})
}

// oneOrg is the org of a request: given, or the caller's only one.
func oneOrg(p authz.Principal, orgID uint32) (uint32, error) {
	if orgID != 0 {
		return orgID, nil
	}
	orgs := readableOrgs(p)
	if len(orgs) != 1 {
		return 0, huma.Error422UnprocessableEntity("org_id is required when you belong to several organizations")
	}
	return orgs[0], nil
}

// findGroup loads a group of one of the caller's orgs; any other id is 404.
func (h *handlers) findGroup(ctx context.Context, id uint32) (authz.Principal, sites.Group, error) {
	p, err := principal(ctx)
	if err != nil {
		return p, sites.Group{}, err
	}
	if h.o.SiteGroups == nil {
		return p, sites.Group{}, huma.Error503ServiceUnavailable("site groups are not available")
	}
	for _, orgID := range readableOrgs(p) {
		ctx := authz.WithTenant(ctx, orgID) // one org at a time (row-level security)
		g, err := h.o.SiteGroups.GetGroup(ctx, orgID, id)
		if errors.Is(err, sites.ErrGroupNotFound) {
			continue
		}
		if err != nil {
			slog.ErrorContext(ctx, "get site group", "err", err)
			return p, g, huma.Error500InternalServerError("could not load the site group")
		}
		return p, g, nil
	}
	return p, sites.Group{}, errNotFound("site group")
}

// groupScope loads a group for a report or an edit: stats:read on every member, else 403 (never a partial number);
// a group the caller can read no member of is 404. perm beyond stats:read (funnels:write) is needed on every
// member as well, else 403. The request is then scoped to the group's org (row-level security).
func (h *handlers) groupScope(ctx context.Context, id uint32, perm authz.Permission) (sites.Group, error) {
	p, g, err := h.findGroup(ctx, id)
	if err != nil {
		return g, err
	}
	members, err := h.o.Sites.SitesByIDs(ctx, g.SiteIDs)
	if err != nil {
		slog.ErrorContext(ctx, "load sites", "err", err)
		return g, huma.Error500InternalServerError("could not check site access")
	}
	readable, allowed := 0, 0
	for _, m := range members {
		if authz.Decide(p, authz.StatsRead, siteResource(m)).Allowed() {
			readable++
		}
		if authz.Decide(p, perm, siteResource(m)).Allowed() {
			allowed++
		}
	}
	switch {
	case readable == 0:
		return g, errNotFound("site group")
	case readable < len(g.SiteIDs):
		return g, problem(http.StatusForbidden, authz.ReasonRole, "this site group includes sites you cannot read; ask an admin for access to all of its sites")
	case allowed < len(g.SiteIDs):
		return g, problem(http.StatusForbidden, authz.ReasonRole, fmt.Sprintf("%s is needed on every site of this group", perm))
	}
	authz.Scope(ctx, g.OrgID)
	h.touchOrg(ctx, p, g.OrgID)
	return g, nil
}

// readsAll reports whether p holds sites:read on every site of ids.
func (h *handlers) readsAll(ctx context.Context, p authz.Principal, ids []uint32) bool {
	list, err := h.o.Sites.SitesByIDs(ctx, ids)
	if err != nil || len(list) != len(ids) {
		return false
	}
	for _, s := range list {
		if !authz.Decide(p, authz.SitesRead, siteResource(s)).Allowed() {
			return false
		}
	}
	return true
}

// checkGroup validates a group: name, 2-50 tracked sites of its org the caller may manage, at least one
// mechanism, and no member with a conflicting preset.
func (h *handlers) checkGroup(ctx context.Context, p authz.Principal, g sites.Group) error {
	if g.Name == "" || len([]rune(g.Name)) > 100 {
		return huma.Error422UnprocessableEntity("name must be 1-100 characters")
	}
	if len(g.SiteIDs) < sites.MinGroupSites || len(g.SiteIDs) > sites.MaxGroupSites {
		return huma.Error422UnprocessableEntity(fmt.Sprintf("a site group needs %d-%d sites", sites.MinGroupSites, sites.MaxGroupSites))
	}
	if !g.Sharing.Any() {
		return huma.Error422UnprocessableEntity("turn on at least one mechanism: cookieless, consented or user_ids")
	}
	members, err := h.o.Sites.SitesByIDs(ctx, g.SiteIDs)
	if err != nil {
		slog.ErrorContext(ctx, "load sites", "err", err)
		return huma.Error500InternalServerError("could not check site access")
	}
	for _, id := range g.SiteIDs {
		i := slices.IndexFunc(members, func(s sites.Site) bool { return s.ID == id })
		if i < 0 || members[i].OrgID != g.OrgID || !authz.Decide(p, authz.SitesManage, siteResource(members[i])).Allowed() {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("site %d is not a site of this organization you can manage", id))
		}
		if h.o.Privacy == nil {
			continue
		}
		pr, err := h.o.Privacy.GetPrivacy(ctx, g.OrgID, id)
		if err != nil {
			return huma.Error500InternalServerError("could not load privacy settings")
		}
		if c := sites.GroupConflict(pr); c != "" {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("%s uses the %s preset, which forbids tracking a person across sites; "+
				"choose Standard or custom settings in its Privacy settings first", members[i].Name, presetName(c)))
		}
	}
	return nil
}

func presetName(id string) string {
	if p, ok := sites.PresetByID(id); ok {
		return p.Name
	}
	return id
}

// siteGroup adds the paused members to g.
func (h *handlers) siteGroup(ctx context.Context, g sites.Group) SiteGroup {
	out := SiteGroup{Group: g, Conflicts: []GroupMemberConflict{}}
	if h.o.Privacy == nil {
		return out
	}
	for _, id := range g.SiteIDs {
		// ponytail: one privacy read per member (groups have at most 50); a list query if group lists grow.
		if pr, err := h.o.Privacy.GetPrivacy(ctx, g.OrgID, id); err == nil {
			if c := sites.GroupConflict(pr); c != "" {
				out.Conflicts = append(out.Conflicts, GroupMemberConflict{SiteID: id, Preset: c})
			}
		}
	}
	return out
}

func (h *handlers) groupOutput(ctx context.Context, orgID, id uint32) (*SiteGroupOutput, error) {
	g, err := h.o.SiteGroups.GetGroup(ctx, orgID, id)
	if err != nil {
		return nil, groupError(ctx, err)
	}
	if h.o.SitesChanged != nil {
		h.o.SitesChanged() // the collector's registry picks up the identity change now
	}
	return &SiteGroupOutput{Body: h.siteGroup(ctx, g)}, nil
}

func groupDetails(g sites.Group, confirmed bool) map[string]any {
	return map[string]any{"name": g.Name, "site_ids": g.SiteIDs, "cookieless": g.Sharing.Cookieless,
		"consented": g.Sharing.Consented, "user_ids": g.Sharing.UserIDs, "controller_confirmed": confirmed}
}

func groupError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, sites.ErrGroupNotFound):
		return errNotFound("site group")
	case errors.Is(err, sites.ErrGroupConflict):
		return huma.Error409Conflict("a site is already in another group, or the name is taken; a site belongs to at most one group")
	case errors.Is(err, sites.ErrInvalidGroup):
		return huma.Error422UnprocessableEntity("members must be tracked sites of the organization (no roll-ups)")
	}
	slog.ErrorContext(ctx, "site group", "err", err)
	return huma.Error500InternalServerError("could not save the site group")
}
