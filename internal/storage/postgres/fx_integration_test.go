//go:build integration

package postgres

import (
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/fx"
)

// TestIntegrationFX stores downloaded exchange rates (00082), lets the fx job load them, and switches the
// subscriptions feature on (00083 widens both feature checks, kept in step by the 00062 trigger).
func TestIntegrationFX(t *testing.T) {
	ctx, _, db := setup(t)
	d1, d2 := time.Date(2030, 1, 3, 0, 0, 0, 0, time.UTC), time.Date(2030, 1, 4, 0, 0, 0, 0, time.UTC)
	if err := db.SaveFXRates(ctx, map[time.Time]map[string]float64{d1: {"USD": 1.1, "GBP": 0.85}, d2: {"USD": 1.2}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveFXRates(ctx, map[time.Time]map[string]float64{d2: {"USD": 1.25}}); err != nil { // a re-download overwrites
		t.Fatal(err)
	}
	got, err := db.FXRates(ctx)
	if err != nil || len(got) != 2 || got[d1]["GBP"] != 0.85 || got[d2]["USD"] != 1.25 {
		t.Fatalf("rates = %v, %v", got, err)
	}

	rates := fx.NewRates()
	if err := (&fx.Job{Store: db, Rates: rates}).RunOnce(ctx); err != nil { // no URL: load only
		t.Fatal(err)
	}
	if r, ok := rates.Rate("USD", "EUR", d2.Add(48*time.Hour)); !ok || r != 1/1.25 {
		t.Errorf("rate after load = %v, %v", r, ok)
	}

	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	s, err := db.CreateSite(ctx, org.ID, "App", "app.example", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetFeatures([]string{"subscriptions", "ecommerce"}); err != nil {
		t.Fatal(err)
	}
	if s, err = db.UpdateSite(ctx, org.ID, s); err != nil || !s.HasFeature("subscriptions") {
		t.Fatalf("update = %+v, %v", s, err)
	}
	var modules string
	if err := db.Pool.QueryRow(ctx, "SELECT modules::text FROM sites WHERE id = $1", s.ID).Scan(&modules); err != nil ||
		modules != "{ecommerce,subscriptions}" {
		t.Errorf("modules = %s, %v", modules, err)
	}
}
