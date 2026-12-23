package api

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mail"
)

// Invitations to an org (registerOrgs registers them in order).

// InvitationInfo is an open invitation.
type InvitationInfo struct {
	ID          int64                  `json:"id"`
	Email       string                 `json:"email"`
	Role        string                 `json:"role"`
	VisitorData bool                   `json:"visitor_data"`
	SiteGrants  []iam.InvitedSiteGrant `json:"site_grants" nullable:"false"`
	Delivery    string                 `json:"delivery" enum:"email,link" doc:"email: sent by adnek (verifies the address); link: shown to the inviter (no SMTP)"`
	InvitedBy   int64                  `json:"invited_by,omitempty"`
	CreatedAt   time.Time              `json:"created_at"`
	ExpiresAt   time.Time              `json:"expires_at"`
}

func invitationInfo(i iam.Invitation) InvitationInfo {
	g := i.SiteGrants
	if g == nil {
		g = []iam.InvitedSiteGrant{}
	}
	return InvitationInfo{ID: i.ID, Email: i.Email, Role: string(i.Role), VisitorData: i.VisitorData, SiteGrants: g,
		Delivery: i.Delivery, InvitedBy: i.InvitedBy, CreatedAt: i.CreatedAt, ExpiresAt: i.ExpiresAt}
}

func registerInvitations(api huma.API, h *handlers) {
	org := func(id uint32) authz.Resource { return authz.Org(id) }

	huma.Register(api, op(huma.Operation{
		OperationID: "listInvitations", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/invitations", Summary: "List open invitations", Tags: []string{"invitations"},
	}, string(authz.MembersManage), false), func(ctx context.Context, in *OrgInput) (*InvitationsOutput, error) {
		if _, err := h.require(ctx, authz.MembersManage, org(in.OrgID)); err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		list, err := h.o.IAM.Invitations(ctx, in.OrgID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &InvitationsOutput{}
		out.Body.Invitations = make([]InvitationInfo, len(list))
		for i, inv := range list {
			out.Body.Invitations[i] = invitationInfo(inv)
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createInvitation", Method: http.MethodPost, Path: "/api/v1/orgs/{org_id}/invitations", DefaultStatus: http.StatusCreated,
		Summary: "Invite someone", Tags: []string{"invitations"},
		Description: "With SMTP the invitation is emailed (accepting it verifies the address); if sending fails it is not saved (503). Without SMTP invite_url is returned once " +
			"for you to pass on; the invitee's address then stays unverified. You can invite up to your own role; inviting an owner " +
			"is session only with step-up. 50 per organization per day.",
	}, string(authz.MembersManage), false), func(ctx context.Context, in *CreateInvitationInput) (*CreatedInvitationOutput, error) {
		p, err := h.require(ctx, authz.MembersManage, org(in.OrgID), ownerStepUp(authz.OrgRole(in.Body.Role))...)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		inv, url, err := h.invite(ctx, p, iam.NewInvitation{OrgID: in.OrgID, Email: in.Body.Email, Role: authz.OrgRole(in.Body.Role),
			VisitorData: in.Body.VisitorData, SiteGrants: in.Body.SiteGrants,
			TTL: time.Duration(in.Body.ExpiresInDays) * 24 * time.Hour}, false, nil)
		if err != nil {
			return nil, err
		}
		out := &CreatedInvitationOutput{}
		out.Body.Invitation, out.Body.InviteURL = invitationInfo(inv), url
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "resendInvitation", Method: http.MethodPost, Path: "/api/v1/orgs/{org_id}/invitations/{id}/resend",
		Summary: "Send an invitation again with a new link", Tags: []string{"invitations"},
		Description: "Replaces the invitation's link (the old one stops working) and restarts its 7-day expiry. With SMTP it is " +
			"emailed again (delivery link is 422); without SMTP delivery link returns invite_url once to pass on, and the address " +
			"then stays unverified. You become the inviter, so you can resend only up to your own role; resending an owner " +
			"invitation is session only with step-up. 3 per invitation per hour; resends count towards the 50 invitations per " +
			"organization per day.",
	}, string(authz.MembersManage), false), func(ctx context.Context, in *ResendInvitationInput) (*CreatedInvitationOutput, error) {
		p, err := h.require(ctx, authz.MembersManage, org(in.OrgID))
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		list, err := h.o.IAM.Invitations(ctx, in.OrgID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		if i := slices.IndexFunc(list, func(inv iam.Invitation) bool { return inv.ID == in.ID }); i >= 0 {
			if _, err := h.require(ctx, authz.MembersManage, org(in.OrgID), ownerStepUp(list[i].Role)...); err != nil {
				return nil, err
			}
		}
		delivery := ""
		if in.Body != nil {
			delivery = in.Body.Delivery
		}
		switch {
		case delivery == "" && mail.Enabled(h.o.Mail):
			delivery = "email"
		case delivery == "":
			delivery = "link"
		case delivery == "email" && !mail.Enabled(h.o.Mail):
			return nil, huma.Error422UnprocessableEntity("email is not configured on this server; use delivery link")
		case delivery == "link" && mail.Enabled(h.o.Mail):
			// SEC-01: with SMTP the invitation must reach the address itself; a link handed to the inviter would let
			// anyone create an account for an address they don't own.
			return nil, huma.Error422UnprocessableEntity("this server sends invitations by email; use delivery email")
		}
		now, orgKey, invKey := time.Now(), itoa(int64(in.OrgID)), itoa(int64(in.OrgID))+":"+itoa(in.ID)
		// Counted up front (like invite), so parallel resends cannot pass the limits together; given back on failure.
		if ra, ok := h.resends.Try(invKey, now); !ok {
			return nil, rateLimited(ra)
		}
		if ra, ok := h.invites.Try(orgKey, now); !ok {
			h.resends.Give(invKey, now)
			return nil, rateLimited(ra)
		}
		tok, inv, err := h.o.IAM.ResendInvitation(ctx, p, in.OrgID, in.ID, delivery)
		if err != nil {
			h.resends.Give(invKey, now)
			h.invites.Give(orgKey, now)
			return nil, iamError(ctx, err)
		}
		url := h.link("/invite", tok)
		out := &CreatedInvitationOutput{}
		out.Body.Invitation = invitationInfo(inv)
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "invitation.resent", TargetType: "invitation", TargetID: itoa(inv.ID),
			Details: map[string]any{"email": inv.Email, "role": inv.Role, "delivery": delivery}})
		if delivery == "link" {
			out.Body.InviteURL = url
		} else if err := h.mailInvite(ctx, p, inv, url); err != nil {
			return nil, huma.Error503ServiceUnavailable("the invitation email could not be sent; try again later")
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "revokeInvitation", Method: http.MethodDelete, Path: "/api/v1/orgs/{org_id}/invitations/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Revoke an invitation", Tags: []string{"invitations"},
	}, string(authz.MembersManage), false), func(ctx context.Context, in *OrgObjectInput) (*struct{}, error) {
		if _, err := h.require(ctx, authz.MembersManage, org(in.OrgID)); err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		if err := h.o.IAM.RevokeInvitation(ctx, in.OrgID, in.ID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "invitation.revoked", TargetType: "invitation", TargetID: itoa(in.ID)})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getInvitation", Method: http.MethodGet, Path: "/api/v1/invitations/{token}",
		Summary: "Preview an invitation", Tags: []string{"invitations"},
		Description: "For the accept page: organization, role and invited address. Unknown, used, revoked and expired links are 404.",
	}, permPublic, false), func(ctx context.Context, in *InvitationTokenInput) (*InvitationPreviewOutput, error) {
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		inv, err := h.o.IAM.Invitation(ctx, in.Token)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &InvitationPreviewOutput{}
		out.Body.OrgName, out.Body.Email, out.Body.Role, out.Body.ExpiresAt = h.orgName(ctx, inv.OrgID), inv.Email, string(inv.Role), inv.ExpiresAt
		if _, err := h.o.IAM.UserByEmail(ctx, inv.Email); err == nil {
			out.Body.AccountExists = true
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "acceptInvitation", Method: http.MethodPost, Path: "/api/v1/invitations/{token}/accept",
		Summary: "Accept an invitation", Tags: []string{"invitations"},
		Description: "Signed in as the invited address: joins the organization. Not signed in: creates the account with name and " +
			"password and signs it in (409 if an account with that address exists; sign in first). The inviter must still be allowed " +
			"to grant the role, else the invitation is void (404). A copied-link invitation does not verify the address; an " +
			"unverified user who already belongs to an organization must verify it first (403 email_not_verified).",
	}, permPublic, false), func(ctx context.Context, in *AcceptInvitationInput) (*AcceptOutput, error) {
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		inv, err := h.o.IAM.Invitation(ctx, in.Token)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &AcceptOutput{}
		out.Body.OrgID = inv.OrgID
		if p, ok := authz.FromContext(ctx); ok {
			if p.Cred.Type != authz.CredSession {
				return nil, decisionError(authz.Decision{Outcome: authz.Forbidden, Reason: authz.ReasonSessionRequired})
			}
			if err := h.o.IAM.AcceptInvitation(ctx, in.Token, p.UserID); err != nil {
				return nil, iamError(ctx, err)
			}
			h.audit(ctx, audit.Event{OrgID: inv.OrgID, Action: "invitation.accepted", TargetType: "invitation", TargetID: itoa(inv.ID)})
			return out, nil
		}
		if _, err := h.o.IAM.UserByEmail(ctx, inv.Email); err == nil {
			return nil, problem(http.StatusConflict, "account_exists", "an account with this address exists; sign in and accept again")
		}
		u, err := h.o.IAM.CreateUser(ctx, iam.NewUser{Email: inv.Email, Name: in.Body.Name, Password: in.Body.Password})
		if err != nil {
			return nil, iamError(ctx, err)
		}
		if err := h.o.IAM.AcceptInvitation(ctx, in.Token, u.ID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: inv.OrgID, ActorType: audit.ActorUser, ActorID: u.ID, ActorLabel: u.Email, Action: "invitation.accepted",
			TargetType: "invitation", TargetID: itoa(inv.ID), Details: map[string]any{"new_user": true}})
		res, err := h.o.IAM.LoginPassword(ctx, u.Email, in.Body.Password, client(ctx), "")
		if err == nil && res.Session != nil {
			out.SetCookie = sessionOut(*res.Session).SetCookie
		}
		return out, nil
	})
}

// invite creates invitation in as inviter p (createInvitation, and an approved invite_member): its sites must be the
// org's, 50 per org per day. With SMTP adnek emails the link (an invitation whose email never left is not kept); without
// it url is the link to pass on, unless emailOnly, which refuses then (invite_member: the client never gets a link).
// more is added to the invitation.created audit details.
func (h *handlers) invite(ctx context.Context, p authz.Principal, in iam.NewInvitation, emailOnly bool, more map[string]any) (iam.Invitation, string, error) {
	for _, g := range in.SiteGrants {
		if err := h.orgSite(ctx, in.OrgID, g.SiteID); err != nil {
			return iam.Invitation{}, "", err
		}
	}
	now, key := time.Now(), itoa(int64(in.OrgID))
	if ra, ok := h.invites.Try(key, now); !ok { // counted up front, so parallel requests cannot pass the limit together
		return iam.Invitation{}, "", rateLimited(ra)
	}
	invited := false
	defer func() {
		if !invited {
			h.invites.Give(key, now)
		}
	}()
	in.Delivery = "link"
	if mail.Enabled(h.o.Mail) {
		in.Delivery = "email"
	} else if emailOnly {
		return iam.Invitation{}, "", huma.Error503ServiceUnavailable("this server sends no email, so adnek cannot send the invitation; " +
			"invite the person in Settings › Members")
	}
	tok, inv, err := h.o.IAM.Invite(ctx, p, in)
	if err != nil {
		return iam.Invitation{}, "", iamError(ctx, err)
	}
	invited = true
	url := h.link("/invite", tok)
	if in.Delivery == "email" {
		if err := h.mailInvite(ctx, p, inv, url); err != nil {
			// SEC-08: an invitation whose email never left is not kept (no orphan to resend as a link).
			if rerr := h.o.IAM.RevokeInvitation(context.WithoutCancel(ctx), in.OrgID, inv.ID); rerr != nil {
				slog.ErrorContext(ctx, "revoke undelivered invitation", "err", rerr)
			}
			return iam.Invitation{}, "", huma.Error503ServiceUnavailable("the invitation email could not be sent and nothing was saved; try again later")
		}
		url = ""
	}
	d := map[string]any{"email": inv.Email, "role": inv.Role, "delivery": in.Delivery}
	for k, v := range more {
		d[k] = v
	}
	h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "invitation.created", TargetType: "invitation", TargetID: itoa(inv.ID), Details: d})
	return inv, url, nil
}

// mailInvite emails an invitation link in the inviter's name; failures are audited as mail.failed.
func (h *handlers) mailInvite(ctx context.Context, p authz.Principal, inv iam.Invitation, url string) error {
	inviter, lang := "", ""
	if u, err := h.o.IAM.User(ctx, p.UserID); err == nil {
		inviter, lang = u.Name, u.Locale
		if inviter == "" {
			inviter = u.Email
		}
	}
	err := h.o.Mail.Send(context.WithoutCancel(ctx), mail.Invite(inv.Email, h.orgName(ctx, inv.OrgID), inviter, string(inv.Role), url, inv.ExpiresAt, lang))
	if err != nil {
		h.mailFailed(ctx, err)
	}
	return err
}
