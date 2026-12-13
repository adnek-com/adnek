//go:build integration

package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
)

// U-01: the bootstrap output prints the same snippet as the UI (sites.Snippet), not a bare one.
func TestBootstrapSnippet(t *testing.T) {
	ctx := t.Context()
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
	t.Setenv("ADNEK_POSTGRES_URL", pgURL)
	t.Setenv("ADNEK_MIGRATE_ON_START", "true")
	t.Setenv("ADNEK_CLICKHOUSE_URL", "clickhouse://adnek@localhost:9000/adnek") // required by the config, not used here
	t.Setenv("ADNEK_BASE_URL", "https://adnek.example.net")
	var out bytes.Buffer
	if err := bootstrap(authz.System(ctx), []string{"--org", "Acme", "--site", "Web", "--domain", "www.example.com"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	// Site 1 is the organization's automatic group (All websites and apps).
	want := `<script defer src="https://adnek.example.net/adnek.js" data-site="2" data-domains="example.com"></script>`
	if !strings.Contains(out.String(), want) {
		t.Errorf("bootstrap output:\n%s\nwant snippet %s", out.String(), want)
	}
}
