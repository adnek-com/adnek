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

// U-01: the bootstrap output prints the same snippet as the UI (sites.Snippet), not a bare one. The domain is
// normalised like a site created in the UI (ARCH-5): a pasted URL becomes its host.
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
	if err := bootstrap(authz.System(ctx), []string{"--org", "Acme", "--site", "Web", "--domain", "https://WWW.Example.com/"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	want := `<script defer src="https://adnek.example.net/adnek.js" data-site="1" data-domains="example.com"></script>`
	if !strings.Contains(out.String(), want) {
		t.Errorf("bootstrap output:\n%s\nwant snippet %s", out.String(), want)
	}
}
