package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// PrivacyStore reads and writes a site's privacy settings, scoped by org. Errors are sites.ErrSiteNotFound
// and sites.ErrInvalidPrivacy.
type PrivacyStore interface {
	GetPrivacy(ctx context.Context, orgID, siteID uint32) (sites.Privacy, error)
	UpdatePrivacy(ctx context.Context, orgID, siteID uint32, p sites.Privacy) (sites.Privacy, error)
}

// Privacy is a site's privacy settings plus the built-in parameter list.
type Privacy struct {
	sites.Privacy
	DefaultExcludedQueryParams []string `json:"default_excluded_query_params" nullable:"false" readOnly:"true" doc:"Parameter names always removed, whatever excluded_query_params says."`
	Preset                     string   `json:"preset" readOnly:"true" enum:"standard,cnil,strict_eu,custom" doc:"The compliance preset whose settings the site has (GET /api/v1/privacy/presets), or custom."`
}

// PrivacyOutput is the response of getPrivacy and updatePrivacy.
type PrivacyOutput struct {
	Body Privacy
}

// PresetsOutput is the response of listCompliancePresets.
type PresetsOutput struct {
	Body []sites.CompliancePreset
}

// PrivacyPatch changes some privacy settings; omitted fields stay. Lists replace the stored list.
type PrivacyPatch struct {
	RetentionMonths     *int             `json:"retention_months,omitempty" enum:"0,6,13,25,37" doc:"Months to keep events; 0 keeps them forever."`
	RespectDNT          *bool            `json:"respect_dnt,omitempty"`
	StoreIPNone         *bool            `json:"store_ip_none,omitempty"`
	ExcludedIPs         *[]string        `json:"excluded_ips,omitempty" maxItems:"100"`
	ExcludedUserAgents  *[]string        `json:"excluded_user_agents,omitempty" maxItems:"50"`
	ExcludedQueryParams *[]string        `json:"excluded_query_params,omitempty" maxItems:"50"`
	AllowedHosts        *[]string        `json:"allowed_hosts,omitempty" maxItems:"50"`
	ReferralExclusions  *[]string        `json:"referral_exclusions,omitempty" maxItems:"50" doc:"Hosts that never count as a referrer (payment providers, single sign-on)."`
	URLRules            *[]sites.URLRule `json:"url_rules,omitempty" maxItems:"20" doc:"URL rewrite rules (pattern, replacement), applied in order before storage; the complete new list."`
	ConsentMode         *string          `json:"consent_mode,omitempty" enum:"optional,cookieless,required"`
	LocationDetail      *string          `json:"location_detail,omitempty" enum:"city,region,country"`
	CrossDomain         *bool            `json:"cross_domain_linking,omitempty" doc:"Continue consented visits across the site's domains."`
	UserIDEnabled       *bool            `json:"user_id_enabled,omitempty" doc:"Keep pseudonymised user ids of consented events."`
	AcceptWithoutKey    *bool            `json:"accept_without_key,omitempty" doc:"Accept events without a publishable key or ingest token (off: dropped, reason no_key)."`
	RecordingSampleRate *int             `json:"recording_sample_rate,omitempty" minimum:"1" maximum:"100" doc:"Share of consented visits recorded (feature recordings), percent."`
	RecordingUnmaskText *bool            `json:"recording_unmask_text,omitempty" doc:"Show page text in recordings (default: masked)."`
	Preset              *string          `json:"preset,omitempty" enum:"standard,cnil,strict_eu" doc:"Apply a compliance preset first; other fields of the patch then change its settings (which makes the site custom)."`
}

// PrivacyPatchInput is the request of updatePrivacy.
type PrivacyPatchInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body PrivacyPatch
}

const privacyDescription = "Host checks, exclusions and parameter removal apply in the collector before anything is stored, " +
	"within the site refresh interval (default 30 s). Retention deletes events older than retention_months once per day."

func registerPrivacy(api huma.API, h *handlers) {
	o := h.o
	out := func(ctx context.Context, p sites.Privacy, err error) (*PrivacyOutput, error) {
		switch {
		case errors.Is(err, sites.ErrSiteNotFound):
			return nil, huma.Error404NotFound("site not found")
		case errors.Is(err, sites.ErrInvalidPrivacy):
			return nil, huma.Error422UnprocessableEntity(err.Error())
		case err != nil:
			slog.ErrorContext(ctx, "privacy store", "err", err)
			return nil, huma.Error500InternalServerError("privacy settings unavailable")
		}
		return &PrivacyOutput{Body: Privacy{Privacy: p, DefaultExcludedQueryParams: sites.DefaultExcludedQueryParams, Preset: p.Preset()}}, nil
	}
	authorize := func(ctx context.Context, perm authz.Permission, id uint32) (uint32, error) {
		_, s, err := h.site(ctx, perm, id)
		if err == nil && o.Privacy == nil {
			err = huma.Error503ServiceUnavailable("privacy settings are not available")
		}
		return s.OrgID, err
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "listCompliancePresets", Method: http.MethodGet, Path: "/api/v1/privacy/presets",
		Summary: "List the compliance presets", Tags: []string{"privacy"},
		Description: "Named sets of privacy settings with what each guarantees and what stays the site owner's job (not legal " +
			"advice, docs/privacy-and-compliance.md). Apply one with updatePrivacy {\"preset\": id}.",
	}, permAuthenticated, false), func(ctx context.Context, _ *struct{}) (*PresetsOutput, error) {
		if _, err := principal(ctx); err != nil {
			return nil, err
		}
		return &PresetsOutput{Body: sites.CompliancePresets}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getPrivacy", Method: http.MethodGet, Path: "/api/v1/sites/{id}/privacy",
		Summary: "Get a site's privacy settings", Description: privacyDescription, Tags: []string{"privacy"},
	}, string(authz.SitesRead), false), func(ctx context.Context, in *SiteInput) (*PrivacyOutput, error) {
		orgID, err := authorize(ctx, authz.SitesRead, in.ID)
		if err != nil {
			return nil, err
		}
		pr, err := o.Privacy.GetPrivacy(ctx, orgID, in.ID)
		return out(ctx, pr, err)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updatePrivacy", Method: http.MethodPatch, Path: "/api/v1/sites/{id}/privacy",
		Summary: "Change a site's privacy settings", Description: "Omitted fields stay; lists replace the stored list. " + privacyDescription,
		Tags: []string{"privacy"},
	}, string(authz.SitesManage), false), func(ctx context.Context, in *PrivacyPatchInput) (*PrivacyOutput, error) {
		orgID, err := authorize(ctx, authz.SitesManage, in.ID)
		if err != nil {
			return nil, err
		}
		pr, err := o.Privacy.GetPrivacy(ctx, orgID, in.ID)
		if err != nil {
			return out(ctx, pr, err)
		}
		b := in.Body
		if b.Preset != nil {
			c, ok := sites.PresetByID(*b.Preset)
			if !ok {
				return nil, huma.Error422UnprocessableEntity("unknown preset")
			}
			pr.ApplyPreset(c)
		}
		set(&pr.RetentionMonths, b.RetentionMonths)
		set(&pr.RespectDNT, b.RespectDNT)
		set(&pr.StoreIPNone, b.StoreIPNone)
		set(&pr.ExcludedIPs, b.ExcludedIPs)
		set(&pr.ExcludedUserAgents, b.ExcludedUserAgents)
		set(&pr.ExcludedQueryParams, b.ExcludedQueryParams)
		set(&pr.AllowedHosts, b.AllowedHosts)
		set(&pr.ReferralExclusions, b.ReferralExclusions)
		set(&pr.URLRules, b.URLRules)
		set(&pr.ConsentMode, b.ConsentMode)
		set(&pr.LocationDetail, b.LocationDetail)
		set(&pr.CrossDomain, b.CrossDomain)
		set(&pr.UserIDEnabled, b.UserIDEnabled)
		set(&pr.AcceptWithoutKey, b.AcceptWithoutKey)
		set(&pr.RecordingSampleRate, b.RecordingSampleRate)
		set(&pr.RecordingUnmaskText, b.RecordingUnmaskText)
		pr, err = o.Privacy.UpdatePrivacy(ctx, orgID, in.ID, pr)
		if err == nil {
			h.audit(ctx, audit.Event{OrgID: orgID, SiteID: in.ID, Action: "site.privacy_changed", TargetType: "site",
				TargetID: strconv.FormatUint(uint64(in.ID), 10), Details: map[string]any{"privacy": b}})
			if o.SitesChanged != nil { // the collector applies hosts, exclusions and parameters right away
				o.SitesChanged()
			}
		}
		return out(ctx, pr, err)
	})
}
