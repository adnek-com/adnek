package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// Embed profiles and embed tokens (MCP concept §6.6, use case 1b; iam/embed.go). Owners and admins (ai:configure)
// define profiles in a browser session with a fresh sign-in; an app's backend mints tokens with a service token
// holding embed:mint and chooses only the subject.

// EmbedProfileStore keeps embed profiles (internal/storage/postgres).
type EmbedProfileStore interface {
	iam.EmbedProfileStore
	ListEmbedProfiles(ctx context.Context, orgID uint32) ([]iam.EmbedProfile, error)
	CreateEmbedProfile(ctx context.Context, p iam.EmbedProfile) (iam.EmbedProfile, error)
	UpdateEmbedProfile(ctx context.Context, p iam.EmbedProfile) (iam.EmbedProfile, error)
}

// embedMints limits minting per credential: a backend mints one token per chat session.
var embedMints = iam.NewLimiter("embed_mint", 300, time.Minute) // 300 per minute: Take(…, 300, …)

// EmbedProfileFields are the settings of an embed profile; on update every field is optional (null keeps it).
type EmbedProfileFields struct {
	Name            *string  `json:"name,omitempty" maxLength:"100" doc:"Shown in AI access and the audit log."`
	SiteIDs         []uint32 `json:"site_ids,omitempty" maxItems:"100" doc:"The websites and apps its tokens may read (1-100; no groups)."`
	FilterDimension *string  `json:"filter_dimension,omitempty" doc:"The trusted dimension every query is filtered on, equal to the token's subject: props.srv_<key> or visit_props.srv_<key>. Only events sent with an ingest token carry srv_ properties."`
	Tools           []string `json:"tools,omitempty" doc:"Allowed MCP tools (query, get_timeseries, get_anomalies, render_chart); default all."`
	Classes         []string `json:"classes,omitempty" doc:"Allowed data classes: aggregate (always) and commerce; never visitor or error_text."`
	TTLMinutes      *int     `json:"ttl_minutes,omitempty" doc:"Lifetime of its tokens in minutes, 1-60 (default 15)."`
	QuotaPerMin     *int     `json:"quota_per_min,omitempty" doc:"Tool calls per minute per subject, 1-600 (default 20)."`
	Enabled         *bool    `json:"enabled,omitempty" doc:"Off: no token is minted and every token of the profile is refused at once (default on)."`
}

func (f EmbedProfileFields) apply(p *iam.EmbedProfile) {
	if f.Name != nil {
		p.Name = *f.Name
	}
	if f.SiteIDs != nil {
		p.SiteIDs = f.SiteIDs
	}
	if f.FilterDimension != nil {
		p.FilterDimension = *f.FilterDimension
	}
	if f.Tools != nil {
		p.Tools = f.Tools
	}
	if f.Classes != nil {
		p.Classes = f.Classes
	}
	if f.TTLMinutes != nil {
		p.TTLMinutes = *f.TTLMinutes
	}
	if f.QuotaPerMin != nil {
		p.QuotaPerMin = *f.QuotaPerMin
	}
	if f.Enabled != nil {
		p.Enabled = *f.Enabled
	}
}

// EmbedProfilesInput is the request of listEmbedProfiles.
type EmbedProfilesInput struct {
	OrgID uint32 `path:"org_id"`
}

// EmbedProfilesOutput is the response of listEmbedProfiles.
type EmbedProfilesOutput struct {
	Body struct {
		Profiles []iam.EmbedProfile `json:"profiles" nullable:"false"`
	}
}

// CreateEmbedProfileInput is the request of createEmbedProfile.
type CreateEmbedProfileInput struct {
	OrgID uint32 `path:"org_id"`
	Body  EmbedProfileFields
}

// UpdateEmbedProfileInput is the request of updateEmbedProfile.
type UpdateEmbedProfileInput struct {
	OrgID uint32 `path:"org_id"`
	ID    int64  `path:"id"`
	Body  EmbedProfileFields
}

// EmbedProfileOutput is the response of createEmbedProfile and updateEmbedProfile.
type EmbedProfileOutput struct {
	Body SavedEmbedProfile
}

// SavedEmbedProfile is a saved embed profile and what to know about the data of its filter property.
type SavedEmbedProfile struct {
	iam.EmbedProfile
	LegacyData string `json:"legacy_data,omitempty" enum:"found,unknown" doc:"found: the filter property has events from before this adnek version accepted srv_ properties only with an ingest token (and the first day after it, while older servers may still have run), so some of those values may have been sent by browsers. Use a new key, or make sure that older data came from your backend. unknown: the check failed or took too long, so there may be such events. Absent: none. Checked when the sites or the filter dimension are saved."`
}

// MintEmbedTokenInput is the request of mintEmbedToken: the profile and the subject, nothing else.
type MintEmbedTokenInput struct {
	Body struct {
		ProfileID int64  `json:"profile_id" doc:"The embed profile (Settings › Security › AI access)."`
		Subject   string `json:"subject" minLength:"1" maxLength:"128" doc:"Whose data the token reads: the value of the profile's filter dimension, e.g. your customer id. 1-128 letters, digits and . _ : @ -."`
	}
}

// MintEmbedTokenOutput is the response of mintEmbedToken.
type MintEmbedTokenOutput struct {
	Body struct {
		Token     string    `json:"token" doc:"The embed token (adke_…): Authorization: Bearer for the MCP endpoint, for this subject only."`
		ExpiresAt time.Time `json:"expires_at"`
		MCPURL    string    `json:"mcp_url" doc:"The MCP endpoint that accepts it (/mcp/embed)."`
	}
}

func registerEmbed(api huma.API, h *handlers) {
	o := h.o
	need := func() error {
		if o.EmbedProfiles == nil {
			return huma.Error503ServiceUnavailable("embed profiles are not available")
		}
		return nil
	}
	tags := []string{"embed"}

	huma.Register(api, op(huma.Operation{
		OperationID: "listEmbedProfiles", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/embed-profiles",
		Summary: "List embed profiles", Tags: tags,
		Description: "What the embed tokens of the organization may do: sites, the trusted filter dimension, tools, data classes, lifetime and quota.",
	}, string(authz.AIConfigure), false), func(ctx context.Context, in *EmbedProfilesInput) (*EmbedProfilesOutput, error) {
		if _, err := h.require(ctx, authz.AIConfigure, authz.Org(in.OrgID)); err != nil {
			return nil, err
		}
		if err := need(); err != nil {
			return nil, err
		}
		list, err := o.EmbedProfiles.ListEmbedProfiles(ctx, in.OrgID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &EmbedProfilesOutput{}
		out.Body.Profiles = list
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createEmbedProfile", Method: http.MethodPost, Path: "/api/v1/orgs/{org_id}/embed-profiles",
		DefaultStatus: http.StatusCreated, Summary: "Create an embed profile", Tags: tags,
		Description: "Owners and admins, in a browser session with a fresh sign-in. The filter dimension must be trusted " +
			"(props.srv_<key> or visit_props.srv_<key>), the classes never include visitor or error_text. Audited as " +
			"embed_profile.created.",
	}, string(authz.AIConfigure), true), func(ctx context.Context, in *CreateEmbedProfileInput) (*EmbedProfileOutput, error) {
		p, err := h.require(ctx, authz.AIConfigure, authz.Org(in.OrgID), authz.Sensitive)
		if err != nil {
			return nil, err
		}
		if err := need(); err != nil {
			return nil, err
		}
		prof := iam.EmbedProfile{OrgID: in.OrgID, Enabled: true, CreatedBy: p.UserID}
		in.Body.apply(&prof)
		if err := h.checkEmbedProfile(ctx, p, &prof); err != nil {
			return nil, err
		}
		prof, err = o.EmbedProfiles.CreateEmbedProfile(ctx, prof)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "embed_profile.created", TargetType: "embed_profile",
			TargetID: strconv.FormatInt(prof.ID, 10), Details: embedDetails(prof)})
		return &EmbedProfileOutput{Body: h.savedEmbedProfile(ctx, prof, true)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateEmbedProfile", Method: http.MethodPatch, Path: "/api/v1/orgs/{org_id}/embed-profiles/{id}",
		Summary: "Change, disable or enable an embed profile", Tags: tags,
		Description: "Fields left out stay. Changes apply to the profile's tokens from their next call (they are narrowed to " +
			"the profile as it is then). Every change needs a browser session with a fresh sign-in, except only disabling " +
			"(`{\"enabled\": false}`), which stops every token of the profile at once. Audited as embed_profile.changed.",
	}, string(authz.AIConfigure), false), func(ctx context.Context, in *UpdateEmbedProfileInput) (*EmbedProfileOutput, error) {
		b := in.Body
		onlyDisable := b.Enabled != nil && !*b.Enabled && b.Name == nil && b.SiteIDs == nil && b.FilterDimension == nil &&
			b.Tools == nil && b.Classes == nil && b.TTLMinutes == nil && b.QuotaPerMin == nil
		var flags []authz.Flag
		if !onlyDisable {
			flags = append(flags, authz.Sensitive)
		}
		p, err := h.require(ctx, authz.AIConfigure, authz.Org(in.OrgID), flags...)
		if err != nil {
			return nil, err
		}
		if err := need(); err != nil {
			return nil, err
		}
		prof, err := o.EmbedProfiles.EmbedProfile(ctx, in.OrgID, in.ID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		b.apply(&prof)
		if err := h.checkEmbedProfile(ctx, p, &prof); err != nil {
			return nil, err
		}
		if prof, err = o.EmbedProfiles.UpdateEmbedProfile(ctx, prof); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "embed_profile.changed", TargetType: "embed_profile",
			TargetID: strconv.FormatInt(prof.ID, 10), Details: embedDetails(prof)})
		return &EmbedProfileOutput{Body: h.savedEmbedProfile(ctx, prof, b.SiteIDs != nil || b.FilterDimension != nil)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "mintEmbedToken", Method: http.MethodPost, Path: "/api/v1/embed-tokens", DefaultStatus: http.StatusCreated,
		Summary: "Mint an embed token", Tags: tags,
		Description: "For an app's backend, once per chat session of one of its users: a service token (adks_…) holding " +
			"embed:mint on every site of the profile mints a short-lived token (adke_…) for /mcp/embed. You choose only the " +
			"subject; sites, the filter dimension, tools, data classes, lifetime and quota come from the profile, so a " +
			"leaked service token cannot mint wider tokens. At most 300 tokens per minute per service token. Audited as " +
			"embed_token.minted with a keyed hash of the subject.",
	}, string(authz.EmbedMint), false), func(ctx context.Context, in *MintEmbedTokenInput) (*MintEmbedTokenOutput, error) {
		p, err := principal(ctx)
		if err != nil {
			return nil, err
		}
		if p.Cred.Type != authz.CredServiceToken || p.AgentAccount != nil {
			return nil, problem(http.StatusForbidden, authz.ReasonRole, "embed tokens are minted with a service token (adks_…) holding embed:mint")
		}
		if err := need(); err != nil {
			return nil, err
		}
		if len(o.EmbedKey) == 0 {
			return nil, huma.Error503ServiceUnavailable("embed tokens need ADNEK_SECRET_KEY")
		}
		now := time.Now()
		key := strconv.FormatInt(p.Cred.ID, 10)
		if retry, ok := embedMints.Take(key, 300, now); !ok {
			return nil, rateLimited(retry)
		}
		prof, err := o.EmbedProfiles.EmbedProfile(ctx, p.OrgID, in.Body.ProfileID)
		if errors.Is(err, iam.ErrNotFound) {
			return nil, errNotFound("embed profile")
		}
		if err != nil {
			return nil, iamError(ctx, err)
		}
		prof.SiteIDs = prof.LiveSiteIDs() // sites in the trash drop out of its tokens (Verify checks again on every use)
		for _, id := range prof.SiteIDs {
			if _, err := h.require(ctx, authz.EmbedMint, authz.Site(prof.OrgID, id, false)); err != nil {
				return nil, err
			}
		}
		switch {
		case !prof.Enabled:
			return nil, problem(http.StatusConflict, "embed_profile_disabled", "the embed profile is disabled")
		case len(prof.SiteIDs) == 0:
			return nil, problem(http.StatusConflict, "embed_profile_no_sites",
				"every website and app of the embed profile is in the trash; restore one or change the profile")
		case !p.Policies[prof.OrgID].MCPEnabled:
			return nil, problem(http.StatusForbidden, authz.ReasonPolicy, "this organization has turned MCP off, so embed tokens would not work")
		}
		tok, c, err := iam.MintEmbed(o.EmbedKey, prof, p.Cred.ID, in.Body.Subject, now)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		details := map[string]any{"profile_id": prof.ID, "expires_at": time.Unix(c.Exp, 0).UTC()}
		if o.AuditIDs != nil { // never the subject itself
			details["subject_hash"] = o.AuditIDs.Hash(prof.OrgID, c.Sub)
		}
		h.audit(ctx, audit.Event{OrgID: prof.OrgID, Action: "embed_token.minted", TargetType: "embed_profile",
			TargetID: strconv.FormatInt(prof.ID, 10), Details: details})
		out := &MintEmbedTokenOutput{}
		out.Body.Token, out.Body.ExpiresAt, out.Body.MCPURL = tok, time.Unix(c.Exp, 0).UTC(), o.BaseURL+iam.EmbedAudience
		return out, nil
	})
}

// checkEmbedProfile validates prof and its sites: websites or apps of its org (no groups) on which p may read reports,
// so a profile never reaches further than the person who defines it. Sites of the stored profile that are now in the
// trash (Trashed) may stay, so the profile can still be changed or disabled; its tokens skip them.
func (h *handlers) checkEmbedProfile(ctx context.Context, p authz.Principal, prof *iam.EmbedProfile) error {
	if err := prof.Validate(); err != nil {
		return iamError(ctx, err)
	}
	list, err := h.o.Sites.SitesByIDs(ctx, prof.SiteIDs)
	if err != nil {
		return iamError(ctx, err)
	}
	for _, id := range prof.SiteIDs {
		if slices.Contains(prof.Trashed, id) {
			continue
		}
		i := slices.IndexFunc(list, func(s sites.Site) bool { return s.ID == id })
		if i < 0 || list[i].OrgID != prof.OrgID {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("site %d is not a website or app of this organization", id))
		}
		if list[i].Kind == sites.KindGroup {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("site %d is a group; list its websites and apps", id))
		}
		if !authz.Decide(p, authz.StatsRead, authz.Site(list[i].OrgID, id, list[i].VisitorLogEnabled)).Allowed() {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("you cannot read reports of site %d", id))
		}
	}
	return nil
}

func embedDetails(p iam.EmbedProfile) map[string]any {
	return map[string]any{"name": p.Name, "site_ids": p.SiteIDs, "filter_dimension": p.FilterDimension, "tools": p.Tools,
		"classes": p.Classes, "ttl_minutes": p.TTLMinutes, "quota_per_min": p.QuotaPerMin, "enabled": p.Enabled}
}

// SavedEmbedProfile.LegacyData values.
const (
	LegacyFound   = "found"
	LegacyUnknown = "unknown"
)

// savedEmbedProfile is the response of a saved profile; with check it tells whether the filter property has data from
// before the collector trusted srv_ properties (Options.LegacyServerProps). A failed check (an error, a timeout) is
// unknown, never clean.
func (h *handlers) savedEmbedProfile(ctx context.Context, p iam.EmbedProfile, check bool) SavedEmbedProfile {
	out := SavedEmbedProfile{EmbedProfile: p}
	if !check || h.o.LegacyServerProps == nil {
		return out
	}
	_, key, _ := strings.Cut(p.FilterDimension, ".") // props.srv_x and visit_props.srv_x both read the events' props
	switch legacy, err := h.o.LegacyServerProps(ctx, p.OrgID, p.SiteIDs, key); {
	case err != nil:
		slog.WarnContext(ctx, "embed profile: legacy srv_ data", "err", err)
		out.LegacyData = LegacyUnknown
	case legacy:
		out.LegacyData = LegacyFound
	}
	return out
}
