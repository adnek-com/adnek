package mcpserver

import (
	"context"
	"errors"
	"net/mail"
	"strings"

	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/authz"
)

// invite_member (MCP concept §11 P4): the one IAM write over MCP, and only a request. It is always T2 (an agent or
// a person in a chat can only ask, write_mode direct and write_without_confirmation change nothing), it runs no API
// request: a person with members:manage approves it in adnek with a fresh sign-in and adnek, as that person, invites
// and emails the invitation (internal/api approvedInvite). The role is at most the requester's, the approver's and
// admin. No role changes, removals, service accounts or tokens exist as tools.

const inviteMemberDescription = "Ask for someone to be invited to your organization. A person with members:manage approves it in " +
	"adnek (T2, with a fresh sign-in); only then adnek emails the invitation. You never get the invitation link. role is at most " +
	"admin and at most your own role; sites adds site roles on top. Needs members:invite (the organization's MCP policy must allow " +
	"inviting members) and email on this server." + writeNote

// InviteMemberInput is the argument of invite_member.
type InviteMemberInput struct {
	Email string             `json:"email" jsonschema:"The person's email address."`
	Role  string             `json:"role" jsonschema:"Organization role: admin, analyst, viewer or member (never owner or billing)."`
	Sites []InviteMemberSite `json:"sites,omitempty" jsonschema:"Optional site roles on top of the organization role, up to 20."`
	WriteOptions
}

// InviteMemberSite is a site role of invite_member.
type InviteMemberSite struct {
	SiteID uint32 `json:"site_id" jsonschema:"A website or app (site_id from list_sites)."`
	Role   string `json:"role" jsonschema:"site_admin, analyst or viewer."`
}

func planInvite(t tools, ctx context.Context, p authz.Principal, in InviteMemberInput) (plan, error) {
	if d := authz.Decide(p, authz.MembersInvite, authz.Org(p.OrgID)); !d.Allowed() {
		return plan{}, denied(d, 0)
	}
	addr, err := mail.ParseAddress(strings.TrimSpace(in.Email))
	if err != nil || addr.Name != "" || len(addr.Address) > 254 {
		return plan{}, errors.New("email must be one plain email address")
	}
	email := strings.ToLower(addr.Address)
	role := authz.OrgRole(in.Role)
	if !role.Valid() {
		return plan{}, errors.New("role must be admin, analyst, viewer or member")
	}
	// The requester, and when the change is planned again at approval the approver with the requester as Agent: each
	// may only ask for roles they could assign themselves, and never above admin.
	for _, who := range []*authz.Principal{&p, p.Agent} {
		if who != nil && !approval.InviteRoleOK(who.Grants.Orgs[p.OrgID].Role, role) {
			return plan{}, deniedError("you may not invite someone as " + in.Role + ": at most admin and at most your own role")
		}
	}
	if len(in.Sites) > 20 {
		return plan{}, errors.New("at most 20 site roles")
	}
	inv := approval.Invite{Email: email, Role: role}
	type siteRole struct {
		Site string `json:"site"`
		Role string `json:"role"`
	}
	shown := struct {
		Email string     `json:"email"`
		Role  string     `json:"role"`
		Sites []siteRole `json:"sites,omitempty"`
	}{Email: email, Role: in.Role}
	for _, g := range in.Sites {
		r := authz.SiteRole(g.Role)
		if !r.Valid() {
			return plan{}, errors.New("a site role must be site_admin, analyst or viewer")
		}
		list, err := t.sitesOf(ctx, p, authz.SitesRead, g.SiteID)
		if err != nil {
			return plan{}, err
		}
		inv.Sites = append(inv.Sites, approval.InviteSite{SiteID: list[0].ID, Role: r})
		shown.Sites = append(shown.Sites, siteRole{Site: list[0].Name, Role: g.Role})
	}
	return plan{tier: T2, orgID: p.OrgID, summary: "Invite " + email + " as " + in.Role + ": once a person with members:manage approves " +
		"it in adnek, adnek emails the invitation",
		change: approval.Change{Perm: authz.MembersInvite, Invite: &inv,
			Diff: approval.Diff{Action: "create", Object: "invitation", Label: email, Fields: fieldsOf(nil, shown)}},
	}, nil
}
