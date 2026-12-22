package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"net/mail"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storenotify"
)

// StoreEndpointStore keeps the store notification endpoints of apps, scoped by org (storage/postgres). Errors:
// sites.ErrSiteNotFound (put: unknown site or no app), sites.ErrStoreEndpointNotFound.
type StoreEndpointStore interface {
	ListStoreEndpoints(ctx context.Context, orgID, siteID uint32) ([]sites.StoreEndpoint, error)
	PutStoreEndpoint(ctx context.Context, e sites.StoreEndpoint) (sites.StoreEndpoint, error)
	UpdateStoreEndpoint(ctx context.Context, e sites.StoreEndpoint) (sites.StoreEndpoint, error)
	DeleteStoreEndpoint(ctx context.Context, orgID, siteID uint32, store string) error
}

// StoreEndpointsOutput is the response of listStoreEndpoints.
type StoreEndpointsOutput struct {
	Body struct {
		Endpoints []sites.StoreEndpoint `json:"endpoints" nullable:"false"`
	}
}

// PutStoreEndpointInput is the request of putStoreEndpoint.
type PutStoreEndpointInput struct {
	ID    uint32 `path:"id" doc:"The app (site id)"`
	Store string `path:"store" enum:"apple,google"`
	Body  struct {
		Enabled        *bool   `json:"enabled,omitempty" doc:"Process notifications (default true for a new endpoint)."`
		ServiceAccount *string `json:"service_account,omitempty" maxLength:"320" doc:"google (required): the push subscription's service account e-mail; only its tokens are accepted."`
		NewURL         bool    `json:"new_url,omitempty" doc:"Replace the URL's secret token: the old URL stops working at once."`
	}
}

// StoreEndpointOutput is the response of putStoreEndpoint.
type StoreEndpointOutput struct {
	Body struct {
		sites.StoreEndpoint
		URL string `json:"url,omitempty" doc:"The endpoint URL with its secret token: only when the endpoint was created or got a new URL; only its hash is stored."`
	}
}

// StoreEndpointInput addresses one endpoint.
type StoreEndpointInput struct {
	ID    uint32 `path:"id" doc:"The app (site id)"`
	Store string `path:"store" enum:"apple,google"`
}

const storeEndpointsDescription = "Store notifications (docs/tracking/mobile-apps.md): App Store Server Notifications V2 " +
	"(apple) and Google Play real-time developer notifications as Pub/Sub push (google) turn subscription changes into " +
	"adnek's subscription events. Each app has one endpoint per store; its URL holds a secret token, shown only when it " +
	"is created or replaced."

func registerStoreEndpoints(api huma.API, h *handlers) {
	o := h.o
	app := func(ctx context.Context, perm authz.Permission, id uint32) (uint32, error) {
		_, s, err := h.site(ctx, perm, id)
		switch {
		case err != nil:
			return 0, err
		case o.StoreEndpoints == nil:
			return 0, huma.Error503ServiceUnavailable("store notifications are not available")
		case s.Kind != sites.KindApp:
			return 0, huma.Error422UnprocessableEntity("store notifications are for apps only")
		}
		return s.OrgID, nil
	}
	fail := func(ctx context.Context, err error) error {
		switch {
		case errors.Is(err, sites.ErrSiteNotFound):
			return errNotFound("site")
		case errors.Is(err, sites.ErrStoreEndpointNotFound):
			return errNotFound("store endpoint")
		}
		slog.ErrorContext(ctx, "store endpoints", "err", err)
		return huma.Error500InternalServerError("store endpoints unavailable")
	}
	changed := func(ctx context.Context, orgID uint32, action string, e sites.StoreEndpoint) {
		h.audit(ctx, audit.Event{OrgID: orgID, SiteID: e.SiteID, Action: action, TargetType: "store_endpoint", TargetID: e.Store,
			Details: map[string]any{"enabled": e.Enabled, "service_account": e.ServiceAccount}})
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "listStoreEndpoints", Method: http.MethodGet, Path: "/api/v1/sites/{id}/store-endpoints",
		Summary: "List the store notification endpoints of an app", Description: storeEndpointsDescription,
		Tags: []string{"tracking"},
	}, string(authz.SitesRead), false), func(ctx context.Context, in *SiteInput) (*StoreEndpointsOutput, error) {
		orgID, err := app(ctx, authz.SitesRead, in.ID)
		if err != nil {
			return nil, err
		}
		list, err := o.StoreEndpoints.ListStoreEndpoints(ctx, orgID, in.ID)
		if err != nil {
			return nil, fail(ctx, err)
		}
		out := &StoreEndpointsOutput{}
		out.Body.Endpoints = append([]sites.StoreEndpoint{}, list...)
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "putStoreEndpoint", Method: http.MethodPut, Path: "/api/v1/sites/{id}/store-endpoints/{store}",
		Summary: "Create or change a store notification endpoint", Description: "Creates the endpoint (with its URL in url) " +
			"or changes it; new_url replaces the secret token. Omitted fields stay. " + storeEndpointsDescription,
		Tags: []string{"tracking"},
	}, string(authz.SitesManage), false), func(ctx context.Context, in *PutStoreEndpointInput) (*StoreEndpointOutput, error) {
		orgID, err := app(ctx, authz.SitesManage, in.ID)
		if err != nil {
			return nil, err
		}
		list, err := o.StoreEndpoints.ListStoreEndpoints(ctx, orgID, in.ID)
		if err != nil {
			return nil, fail(ctx, err)
		}
		e := sites.StoreEndpoint{OrgID: orgID, SiteID: in.ID, Store: in.Store, Enabled: true}
		exists := false
		for _, x := range list {
			if x.Store == in.Store {
				e, exists = x, true
			}
		}
		set(&e.Enabled, in.Body.Enabled)
		if a := in.Body.ServiceAccount; a != nil {
			acct := strings.ToLower(strings.TrimSpace(*a))
			if acct != "" {
				if m, err := mail.ParseAddress(acct); err != nil || m.Address != acct || in.Store != sites.StoreGoogle {
					return nil, huma.Error422UnprocessableEntity("service_account must be an e-mail address (google only)")
				}
			}
			e.ServiceAccount = acct
		}
		if in.Store == sites.StoreGoogle && e.ServiceAccount == "" { // anyone can mint a Google token for the URL
			return nil, huma.Error422UnprocessableEntity("google endpoints need service_account: the e-mail of the push subscription's service account")
		}
		out := &StoreEndpointOutput{}
		action := "site.store_endpoint_updated"
		if !exists || in.Body.NewURL {
			token := newStoreToken()
			sum := sha256.Sum256([]byte(token))
			e.Hash = hex.EncodeToString(sum[:])
			e, err = o.StoreEndpoints.PutStoreEndpoint(ctx, e)
			out.Body.URL = strings.TrimRight(o.BaseURL, "/") + storenotify.Path + in.Store + "/" + token
			action = map[bool]string{false: "site.store_endpoint_created", true: "site.store_endpoint_new_url"}[exists]
		} else {
			e, err = o.StoreEndpoints.UpdateStoreEndpoint(ctx, e)
		}
		if err != nil {
			return nil, fail(ctx, err)
		}
		changed(ctx, orgID, action, e)
		out.Body.StoreEndpoint = e
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteStoreEndpoint", Method: http.MethodDelete, Path: "/api/v1/sites/{id}/store-endpoints/{store}",
		DefaultStatus: http.StatusNoContent, Summary: "Delete a store notification endpoint",
		Description: "Its URL stops working at once (404). " + storeEndpointsDescription, Tags: []string{"tracking"},
	}, string(authz.SitesManage), false), func(ctx context.Context, in *StoreEndpointInput) (*struct{}, error) {
		orgID, err := app(ctx, authz.SitesManage, in.ID)
		if err != nil {
			return nil, err
		}
		if err := o.StoreEndpoints.DeleteStoreEndpoint(ctx, orgID, in.ID, in.Store); err != nil {
			return nil, fail(ctx, err)
		}
		changed(ctx, orgID, "site.store_endpoint_deleted", sites.StoreEndpoint{SiteID: in.ID, Store: in.Store})
		return nil, nil
	})
}

// newStoreToken is the secret path token of a store endpoint: 32 random bytes, URL-safe.
func newStoreToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
