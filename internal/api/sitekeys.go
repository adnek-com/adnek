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
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// SiteKeyStore keeps the publishable keys of sites, scoped by org (storage/postgres). Errors: sites.ErrSiteNotFound,
// sites.ErrKeyNotFound, sites.ErrInvalidKey.
type SiteKeyStore interface {
	ListSiteKeys(ctx context.Context, orgID, siteID uint32) ([]sites.Key, error)
	CreateSiteKey(ctx context.Context, k sites.Key) (sites.Key, error)
	UpdateSiteKey(ctx context.Context, k sites.Key) (sites.Key, error)
	RevokeSiteKey(ctx context.Context, orgID, siteID uint32, id int64) error
}

// SiteKeysOutput is the response of listSiteKeys.
type SiteKeysOutput struct {
	Body struct {
		Keys []sites.Key `json:"keys" nullable:"false"`
	}
}

// SiteKeyOutput is the response of updateSiteKey.
type SiteKeyOutput struct {
	Body sites.Key
}

// CreatedSiteKey is a new key with its plaintext, which is shown only here.
type CreatedSiteKey struct {
	sites.Key
	Plaintext string `json:"key" doc:"The publishable key (adkw_…). Shown only once; only its SHA-256 is stored."`
}

// CreatedSiteKeyOutput is the response of createSiteKey.
type CreatedSiteKeyOutput struct {
	Body CreatedSiteKey
}

// SiteKeyCreateInput is the request of createSiteKey.
type SiteKeyCreateInput struct {
	ID   uint32 `path:"id" doc:"The website or app (site id)"`
	Body struct {
		Name           string   `json:"name" minLength:"1" maxLength:"100" doc:"Display name, e.g. Website snippet or iOS app."`
		AllowedOrigins []string `json:"allowed_origins,omitempty" maxItems:"20" doc:"Origins such as https://www.example.com that browsers may use the key from; empty: any."`
	}
}

// SiteKeyInput addresses one key of a site.
type SiteKeyInput struct {
	ID    uint32 `path:"id" doc:"The website or app (site id)"`
	KeyID int64  `path:"key_id" doc:"The key id"`
}

// SiteKeyPatchInput is the request of updateSiteKey.
type SiteKeyPatchInput struct {
	SiteKeyInput
	Body struct {
		Name           *string   `json:"name,omitempty" minLength:"1" maxLength:"100"`
		AllowedOrigins *[]string `json:"allowed_origins,omitempty" maxItems:"20" doc:"Replaces the stored list; empty: any origin."`
	}
}

const siteKeysDescription = "Publishable keys (adkw_…) identify the integration that sends events to POST /api/v1/ingest/events " +
	"or /api/event (body field key or ?key=): they are public (page source, app binaries), belong to one website or app, and several " +
	"can be active at once, so a key can be rotated with overlap and revoked without touching the site id. With the privacy setting " +
	"accept_without_key off, events without a key or ingest token are dropped. Collectors pick up changes within the site refresh " +
	"interval (default 30 s). Server-side integrations use a service token with ingest:write instead."

func registerSiteKeys(api huma.API, h *handlers) {
	o := h.o
	site := func(ctx context.Context, perm authz.Permission, id uint32) (uint32, error) {
		_, s, err := h.site(ctx, perm, id)
		if err == nil && o.SiteKeys == nil {
			err = huma.Error503ServiceUnavailable("publishable keys are not available")
		}
		return s.OrgID, err
	}
	fail := func(ctx context.Context, err error) error {
		switch {
		case errors.Is(err, sites.ErrSiteNotFound):
			return errNotFound("site")
		case errors.Is(err, sites.ErrKeyNotFound):
			return errNotFound("key")
		case errors.Is(err, sites.ErrInvalidKey):
			return huma.Error422UnprocessableEntity(err.Error())
		}
		slog.ErrorContext(ctx, "site keys", "err", err)
		return huma.Error500InternalServerError("publishable keys unavailable")
	}
	changed := func(ctx context.Context, orgID uint32, action string, k sites.Key) {
		h.audit(ctx, audit.Event{OrgID: orgID, SiteID: k.SiteID, Action: action, TargetType: "site_key",
			TargetID: strconv.FormatInt(k.ID, 10), Details: map[string]any{"name": k.Name, "allowed_origins": k.AllowedOrigins}})
		if o.SitesChanged != nil { // this process's collector knows the change at once
			o.SitesChanged()
		}
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "listSiteKeys", Method: http.MethodGet, Path: "/api/v1/sites/{id}/keys",
		Summary: "List the publishable keys of a site", Description: "Active keys first, then revoked ones. " + siteKeysDescription,
		Tags: []string{"tracking"},
	}, string(authz.SitesRead), false), func(ctx context.Context, in *SiteInput) (*SiteKeysOutput, error) {
		orgID, err := site(ctx, authz.SitesRead, in.ID)
		if err != nil {
			return nil, err
		}
		list, err := o.SiteKeys.ListSiteKeys(ctx, orgID, in.ID)
		if err != nil {
			return nil, fail(ctx, err)
		}
		out := &SiteKeysOutput{}
		out.Body.Keys = append([]sites.Key{}, list...)
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createSiteKey", Method: http.MethodPost, Path: "/api/v1/sites/{id}/keys", DefaultStatus: http.StatusCreated,
		Summary: "Create a publishable key", Description: "The response carries the key once (key); only its hash is stored. " +
			"Groups have no keys. " + siteKeysDescription,
		Tags: []string{"tracking"},
	}, string(authz.SitesManage), false), func(ctx context.Context, in *SiteKeyCreateInput) (*CreatedSiteKeyOutput, error) {
		orgID, err := site(ctx, authz.SitesManage, in.ID)
		if err != nil {
			return nil, err
		}
		name := in.Body.Name
		origins, err := sites.NormalizeKey(&name, in.Body.AllowedOrigins)
		if err != nil {
			return nil, fail(ctx, err)
		}
		plain := iam.NewToken(iam.PrefixPublishable)
		p, _ := authz.FromContext(ctx)
		k, err := o.SiteKeys.CreateSiteKey(ctx, sites.Key{OrgID: orgID, SiteID: in.ID, Name: name, AllowedOrigins: origins,
			Hash: iam.HashToken(plain), Last4: plain[len(plain)-4:], CreatedBy: p.UserID})
		if err != nil {
			return nil, fail(ctx, err)
		}
		changed(ctx, orgID, "site.key_created", k)
		return &CreatedSiteKeyOutput{Body: CreatedSiteKey{Key: k, Plaintext: plain}}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateSiteKey", Method: http.MethodPatch, Path: "/api/v1/sites/{id}/keys/{key_id}",
		Summary: "Rename a publishable key or change its allowed origins", Description: "Omitted fields stay; revoked keys " +
			"cannot be changed. " + siteKeysDescription,
		Tags: []string{"tracking"},
	}, string(authz.SitesManage), false), func(ctx context.Context, in *SiteKeyPatchInput) (*SiteKeyOutput, error) {
		orgID, err := site(ctx, authz.SitesManage, in.ID)
		if err != nil {
			return nil, err
		}
		list, err := o.SiteKeys.ListSiteKeys(ctx, orgID, in.ID)
		if err != nil {
			return nil, fail(ctx, err)
		}
		var k sites.Key
		for _, x := range list {
			if x.ID == in.KeyID && x.RevokedAt == nil {
				k = x
			}
		}
		if k.ID == 0 {
			return nil, errNotFound("key")
		}
		set(&k.Name, in.Body.Name)
		set(&k.AllowedOrigins, in.Body.AllowedOrigins)
		if k.AllowedOrigins, err = sites.NormalizeKey(&k.Name, k.AllowedOrigins); err != nil {
			return nil, fail(ctx, err)
		}
		if k, err = o.SiteKeys.UpdateSiteKey(ctx, k); err != nil {
			return nil, fail(ctx, err)
		}
		changed(ctx, orgID, "site.key_updated", k)
		return &SiteKeyOutput{Body: k}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "revokeSiteKey", Method: http.MethodDelete, Path: "/api/v1/sites/{id}/keys/{key_id}",
		DefaultStatus: http.StatusNoContent, Summary: "Revoke a publishable key",
		Description: "Events with the key are rejected (400) once the collectors refreshed (default within 30 s). The key stays " +
			"listed as revoked. " + siteKeysDescription,
		Tags: []string{"tracking"},
	}, string(authz.SitesManage), false), func(ctx context.Context, in *SiteKeyInput) (*struct{}, error) {
		orgID, err := site(ctx, authz.SitesManage, in.ID)
		if err != nil {
			return nil, err
		}
		if err := o.SiteKeys.RevokeSiteKey(ctx, orgID, in.ID, in.KeyID); err != nil {
			return nil, fail(ctx, err)
		}
		changed(ctx, orgID, "site.key_revoked", sites.Key{ID: in.KeyID, SiteID: in.ID})
		return nil, nil
	})
}
