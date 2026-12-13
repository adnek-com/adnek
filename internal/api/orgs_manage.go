package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// Organization management: list, create, rename, delete. Members, invitations and the rest of
// an org's administration are in orgs.go.

// OrgStore creates, renames and deletes organizations.
type OrgStore interface {
	// CreateOrgWithOwner creates an org and makes userID its owner, in one transaction.
	CreateOrgWithOwner(ctx context.Context, name string, userID int64) (uint32, error)
	RenameOrg(ctx context.Context, orgID uint32, name string) error
	// DeleteOrg deletes the org and everything in Postgres that belongs to it (sites, goals, members, tokens, ...).
	DeleteOrg(ctx context.Context, orgID uint32) error
}

// OrgDefaultsStore reads and sets the site type new sites of an org start as.
type OrgDefaultsStore interface {
	OrgDefaultProfile(ctx context.Context, orgID uint32) (string, error)
	SetOrgDefaultProfile(ctx context.Context, orgID uint32, profile string) error
}

// orgDefaultProfile is the site type new sites of org start as; website without a store or on error.
func (h *handlers) orgDefaultProfile(ctx context.Context, orgID uint32) string {
	if h.o.OrgDefaults != nil {
		if p, err := h.o.OrgDefaults.OrgDefaultProfile(ctx, orgID); err == nil && p != "" {
			return p
		}
	}
	return sites.ProfileWebsite
}

// orgCreatesPerDay bounds how many organizations one user creates per day (abuse, not a quota).
const orgCreatesPerDay = 10

// OrgInfo is an organization with the caller's role in it.
type OrgInfo struct {
	ID                 uint32 `json:"id"`
	Name               string `json:"name"`
	Role               string `json:"role" doc:"The caller's org role (owner, admin, analyst, viewer, member, billing)"`
	DefaultSiteProfile string `json:"default_site_profile" enum:"website,shop,saas,landing,app" doc:"Site type new sites start as when createSite names no profile; Add site preselects it."`
}

// OrgsOutput is the response of listOrgs.
type OrgsOutput struct {
	Body struct {
		Orgs []OrgInfo `json:"orgs" nullable:"false"`
	}
}

// OrgOutput is the response of getOrg, createOrg and updateOrg.
type OrgOutput struct {
	Body OrgInfo
}

// OrgNameBody names an organization.
type OrgNameBody struct {
	Name string `json:"name" minLength:"1" maxLength:"200" doc:"Display name (surrounding spaces are removed)"`
}

// CreateOrgInput is the request of createOrg.
type CreateOrgInput struct {
	Body OrgNameBody
}

// OrgUpdateBody changes some settings of an organization; omitted fields stay.
type OrgUpdateBody struct {
	Name               string `json:"name,omitempty" maxLength:"200" doc:"Display name (surrounding spaces are removed)"`
	DefaultSiteProfile string `json:"default_site_profile,omitempty" enum:"website,shop,saas,landing,app" doc:"Site type new sites start as"`
}

// UpdateOrgInput is the request of updateOrg.
type UpdateOrgInput struct {
	OrgID uint32 `path:"org_id" doc:"Organization id"`
	Body  OrgUpdateBody
}

// DeleteOrgInput is the request of deleteOrg.
type DeleteOrgInput struct {
	OrgID uint32 `path:"org_id" doc:"Organization id"`
	Body  struct {
		ConfirmName string `json:"confirm_name" minLength:"1" maxLength:"200" doc:"The organization's current name, typed by the user to confirm"`
	}
}

// orgNameError validates a trimmed org name (the schema checks the raw length).
func orgNameError(name string) error {
	if name == "" || utf8.RuneCountInString(name) > 200 {
		return huma.Error422UnprocessableEntity("name must be 1-200 characters")
	}
	return nil
}

func registerOrgManage(api huma.API, h *handlers) {
	o := h.o
	creates := iam.NewLimiter("org_creates", orgCreatesPerDay, 24*time.Hour)
	available := func() error {
		if o.Orgs == nil {
			return huma.Error503ServiceUnavailable("organization management is not available")
		}
		return nil
	}
	info := func(ctx context.Context, p authz.Principal, id uint32) OrgInfo {
		return OrgInfo{ID: id, Name: h.orgName(ctx, id), Role: string(p.Grants.Orgs[id].Role), DefaultSiteProfile: h.orgDefaultProfile(ctx, id)}
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "listOrgs", Method: http.MethodGet, Path: "/api/v1/orgs",
		Summary: "List your organizations", Description: "The token's organization, or every organization of a signed-in user, with the caller's role.",
		Tags: []string{"orgs"},
	}, string(authz.OrgRead), false), func(ctx context.Context, _ *struct{}) (*OrgsOutput, error) {
		p, err := principal(ctx)
		if err != nil {
			return nil, err
		}
		out := &OrgsOutput{}
		out.Body.Orgs = []OrgInfo{}
		ids := readableOrgs(p)
		slices.Sort(ids)
		for _, id := range ids {
			if authz.Decide(p, authz.OrgRead, authz.Org(id)).Allowed() {
				out.Body.Orgs = append(out.Body.Orgs, info(ctx, p, id))
			}
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getOrg", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}",
		Summary: "Get an organization", Tags: []string{"orgs"},
	}, string(authz.OrgRead), false), func(ctx context.Context, in *OrgInput) (*OrgOutput, error) {
		p, err := h.require(ctx, authz.OrgRead, authz.Org(in.OrgID))
		if err != nil {
			return nil, err
		}
		return &OrgOutput{Body: info(ctx, p, in.OrgID)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createOrg", Method: http.MethodPost, Path: "/api/v1/orgs", DefaultStatus: http.StatusCreated,
		Summary: "Create an organization", Tags: []string{"orgs"},
		Description: "Session only. The caller becomes its owner. Any signed-in user may create organizations unless the instance " +
			"sets ADNEK_ALLOW_ORG_CREATE=false (then instance admins only); at most 10 per user and day.",
	}, permAccount, true), func(ctx context.Context, in *CreateOrgInput) (*OrgOutput, error) {
		p, _, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if err := available(); err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		if !o.AllowOrgCreate {
			u, err := o.IAM.User(ctx, p.UserID)
			if err != nil {
				return nil, iamError(ctx, err)
			}
			if !u.IsInstanceAdmin {
				return nil, problem(http.StatusForbidden, authz.ReasonPolicy, "only instance administrators may create organizations on this instance")
			}
		}
		name := strings.TrimSpace(in.Body.Name)
		if err := orgNameError(name); err != nil {
			return nil, err
		}
		key, now := fmt.Sprint(p.UserID), time.Now()
		if ra, blocked := creates.Blocked(key, now); blocked {
			return nil, rateLimited(ra)
		}
		id, err := o.Orgs.CreateOrgWithOwner(ctx, name, p.UserID)
		if err != nil {
			slog.ErrorContext(ctx, "create org", "err", err)
			return nil, huma.Error500InternalServerError("could not create the organization")
		}
		creates.Add(key, now)
		h.audit(ctx, audit.Event{OrgID: id, Action: "org.created", TargetType: "org", TargetID: fmt.Sprint(id),
			Details: map[string]any{"name": name}})
		return &OrgOutput{Body: OrgInfo{ID: id, Name: name, Role: string(authz.RoleOwner), DefaultSiteProfile: sites.ProfileWebsite}}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateOrg", Method: http.MethodPatch, Path: "/api/v1/orgs/{org_id}",
		Summary: "Update an organization", Tags: []string{"orgs"},
		Description: "Renames it and/or sets the site type its new sites start as (default_site_profile). Omitted fields stay.",
	}, string(authz.OrgManage), false), func(ctx context.Context, in *UpdateOrgInput) (*OrgOutput, error) {
		p, err := h.require(ctx, authz.OrgManage, authz.Org(in.OrgID))
		if err != nil {
			return nil, err
		}
		if err := available(); err != nil {
			return nil, err
		}
		before := h.orgName(ctx, in.OrgID)
		name := strings.TrimSpace(in.Body.Name)
		if in.Body.Name == "" {
			name = before
		} else if err := orgNameError(name); err != nil {
			return nil, err
		}
		if name != before {
			if err := o.Orgs.RenameOrg(ctx, in.OrgID, name); err != nil {
				slog.ErrorContext(ctx, "rename org", "err", err)
				return nil, huma.Error500InternalServerError("could not rename the organization")
			}
			h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "org.renamed", TargetType: "org", TargetID: fmt.Sprint(in.OrgID),
				Details: map[string]any{"name": map[string]string{"from": before, "to": name}}})
		}
		profile := h.orgDefaultProfile(ctx, in.OrgID)
		if want := in.Body.DefaultSiteProfile; want != "" && want != profile {
			if o.OrgDefaults == nil {
				return nil, huma.Error503ServiceUnavailable("organization defaults are not available")
			}
			if err := o.OrgDefaults.SetOrgDefaultProfile(ctx, in.OrgID, want); err != nil {
				slog.ErrorContext(ctx, "set org default profile", "err", err)
				return nil, huma.Error500InternalServerError("could not save the default site type")
			}
			h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "org.updated", TargetType: "org", TargetID: fmt.Sprint(in.OrgID),
				Details: map[string]any{"default_site_profile": map[string]string{"from": profile, "to": want}}})
			profile = want
		}
		return &OrgOutput{Body: OrgInfo{ID: in.OrgID, Name: name, Role: string(p.Grants.Orgs[in.OrgID].Role), DefaultSiteProfile: profile}}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteOrg", Method: http.MethodDelete, Path: "/api/v1/orgs/{org_id}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete an organization and all its data", Tags: []string{"orgs"},
		Description: "Owner only, session only, step-up. confirm_name must equal the organization's name. Deletes its sites, goals, " +
			"members, invitations, service accounts, tokens and settings at once and every site's events in the background. " +
			"The audit log of the organization is kept. Cannot be undone.",
	}, string(authz.OrgDelete), true), func(ctx context.Context, in *DeleteOrgInput) (*struct{}, error) {
		if _, err := h.require(ctx, authz.OrgDelete, authz.Org(in.OrgID)); err != nil { // intrinsically sensitive (§3.4)
			return nil, err
		}
		if err := available(); err != nil {
			return nil, err
		}
		name := h.orgName(ctx, in.OrgID)
		if name == "" || strings.TrimSpace(in.Body.ConfirmName) != name {
			return nil, huma.Error422UnprocessableEntity("confirm_name does not match the organization name")
		}
		list, err := o.Sites.ListSitesByOrg(ctx, in.OrgID)
		if err != nil {
			slog.ErrorContext(ctx, "list sites", "err", err)
			return nil, huma.Error500InternalServerError("could not list the organization's sites")
		}
		if err := o.Orgs.DeleteOrg(ctx, in.OrgID); err != nil {
			slog.ErrorContext(ctx, "delete org", "err", err)
			return nil, huma.Error500InternalServerError("could not delete the organization")
		}
		ids := make([]uint32, len(list))
		for i, s := range list {
			ids[i] = s.ID
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "org.deleted", TargetType: "org", TargetID: fmt.Sprint(in.OrgID),
			Details: map[string]any{"name": name, "site_ids": ids}})
		if o.SitesChanged != nil {
			o.SitesChanged()
		}
		for _, s := range list { // the same background deletion as deleteSite, audited per site
			h.deleteSiteEvents(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, TargetType: "site", TargetID: fmt.Sprint(s.ID)})
		}
		return nil, nil
	})
}
