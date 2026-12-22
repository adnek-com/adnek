//go:build integration

package app

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// SUP-8: while ADNEK_ADMIN_PASSWORD still opens the administrator it created, every start warns; once the password
// differs (changed in the UI) it does not.
func TestWarnAdminPassword(t *testing.T) {
	ctx := authz.System(t.Context())
	pgc, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("adnek"), tcpostgres.WithUsername("adnek"), tcpostgres.WithPassword("adnek"),
		tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, pgc)
	if err != nil {
		t.Fatal(err)
	}
	pgURL, err := pgc.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(ctx, pgURL); err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(ctx, pgURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc, err := iam.New(db, iam.Config{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{AdminEmail: "admin@example.com", AdminPassword: "correct horse battery staple"}
	if _, err := svc.BootstrapAdmin(ctx, iam.Bootstrap{Email: cfg.AdminEmail, Password: cfg.AdminPassword}); err != nil {
		t.Fatal(err)
	}
	warned := func(c config.Config) bool {
		var buf bytes.Buffer
		warnAdminPassword(ctx, svc, c, slog.New(slog.NewTextHandler(&buf, nil)))
		return strings.Contains(buf.String(), "ADNEK_ADMIN_PASSWORD")
	}
	if !warned(cfg) {
		t.Error("no warning while the bootstrap password is unchanged")
	}
	changed := cfg
	changed.AdminPassword = "another long passphrase"
	if warned(changed) {
		t.Error("warning although the password differs")
	}
}
