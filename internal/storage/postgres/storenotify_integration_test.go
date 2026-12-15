//go:build integration

package postgres

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// Migration 00124: store endpoints only for apps, one per store, looked up by token hash with system scope and hidden
// from other orgs; processed notifications are remembered once, trial states are kept and forgotten.
func TestIntegrationStoreEndpoints(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.CreateOrg(ctx, "Other")
	if err != nil {
		t.Fatal(err)
	}
	web, err := db.CreateSite(ctx, org.ID, "Shop", "shop.example", "", "")
	if err != nil {
		t.Fatal(err)
	}
	app, err := db.CreateSite(ctx, org.ID, "Shop app", "com.example.shop", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `UPDATE sites SET kind = 'app' WHERE id = $1`, app.ID); err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 64)
	if _, err := db.PutStoreEndpoint(ctx, sites.StoreEndpoint{OrgID: org.ID, SiteID: web.ID, Store: sites.StoreApple, Hash: hash,
		Enabled: true}); !errors.Is(err, sites.ErrSiteNotFound) {
		t.Fatalf("endpoint of a website: %v", err)
	}
	e, err := db.PutStoreEndpoint(ctx, sites.StoreEndpoint{OrgID: org.ID, SiteID: app.ID, Store: sites.StoreApple, Hash: hash, Enabled: true})
	if err != nil || !e.Enabled || e.CreatedAt.IsZero() {
		t.Fatalf("put = %+v, %v", e, err)
	}
	// A new URL replaces the hash in the same row.
	if _, err := db.PutStoreEndpoint(ctx, sites.StoreEndpoint{OrgID: org.ID, SiteID: app.ID, Store: sites.StoreApple,
		Hash: strings.Repeat("b", 64), Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.StoreEndpoint(ctx, sites.StoreApple, hash); !errors.Is(err, sites.ErrStoreEndpointNotFound) {
		t.Errorf("old hash: %v", err)
	}
	sys := authz.System(t.Context())
	got, err := db.StoreEndpoint(sys, sites.StoreApple, strings.Repeat("b", 64))
	if err != nil || got.OrgID != org.ID || got.SiteID != app.ID || !got.Enabled {
		t.Fatalf("by hash = %+v, %v", got, err)
	}
	if _, err := db.StoreEndpoint(sys, sites.StoreGoogle, strings.Repeat("b", 64)); !errors.Is(err, sites.ErrStoreEndpointNotFound) {
		t.Errorf("other store: %v", err)
	}
	if _, err := db.StoreEndpoint(authz.WithTenant(t.Context(), other.ID), sites.StoreApple, strings.Repeat("b", 64)); !errors.Is(err, sites.ErrStoreEndpointNotFound) {
		t.Errorf("seen from another org: %v", err)
	}
	if _, err := db.UpdateStoreEndpoint(ctx, sites.StoreEndpoint{OrgID: org.ID, SiteID: app.ID, Store: sites.StoreApple}); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Second)
	if err := db.StoreReceived(ctx, app.ID, sites.StoreApple, at); err != nil {
		t.Fatal(err)
	}
	list, err := db.ListStoreEndpoints(ctx, org.ID, app.ID)
	if err != nil || len(list) != 1 || list[0].Enabled || list[0].LastReceivedAt == nil || !list[0].LastReceivedAt.Equal(at) {
		t.Fatalf("list = %+v, %v", list, err)
	}

	for i, want := range []bool{true, false} {
		if n, err := db.RememberStore(ctx, app.ID, sites.StoreApple, "uuid-1", false); err != nil || n != want {
			t.Errorf("remember #%d = %v, %v; want %v", i, n, err, want)
		}
	}
	if _, err := db.RememberStore(ctx, app.ID, sites.StoreApple, "trial:1000", true); err != nil {
		t.Fatal(err)
	}
	if seen, err := db.SeenStore(ctx, app.ID, sites.StoreApple, "trial:1000"); err != nil || !seen {
		t.Errorf("trial seen = %v, %v", seen, err)
	}
	if had, err := db.ForgetStore(ctx, app.ID, sites.StoreApple, "trial:1000"); err != nil || !had {
		t.Errorf("forget = %v, %v", had, err)
	}
	if seen, _ := db.SeenStore(ctx, app.ID, sites.StoreApple, "trial:1000"); seen {
		t.Error("trial still seen")
	}
	if err := db.DeleteStoreEndpoint(ctx, org.ID, app.ID, sites.StoreApple); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteStoreEndpoint(ctx, org.ID, app.ID, sites.StoreApple); !errors.Is(err, sites.ErrStoreEndpointNotFound) {
		t.Errorf("second delete: %v", err)
	}
}
