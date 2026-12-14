package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/adnek-com/adnek/internal/enrich"
)

// geoipCmd downloads the GeoIP database once (outside the worker, which keeps it current itself with
// ADNEK_GEOIP_URL; the distroless image has no shell or wget). Like deploy/compose's geoip service: keep a fresh file
// (enrich.GeoIPMaxAge), else try this month's file, then last month's, and keep an existing file if both fail.
func geoipCmd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "download" { //nolint:gosec // G602 false positive: length checked first
		return fmt.Errorf("%w: adnek geoip download [--out FILE] [--url URL]", errUsage)
	}
	fs := newFlags("geoip download", stderr)
	out := fs.String("out", envOr("ADNEK_GEOIP_PATH", "dbip-city-lite.mmdb"), "target file")
	url := fs.String("url", envOr("ADNEK_GEOIP_URL", enrich.DefaultGeoIPURL), "download URL; {month} is replaced by YYYY-MM (this month, then last month); .gz is unpacked")
	if err := parse(fs, args[1:]); err != nil { //nolint:gosec // G602 false positive: len(args) >= 1 after the check above
		return err
	}
	if enrich.GeoIPFresh(*out, time.Now()) {
		_, err := fmt.Fprintf(stdout, "geoip: %s is up to date\n", *out)
		return err
	}
	u, err := enrich.FetchGeoIP(ctx, *url, *out, time.Now())
	if err == nil {
		_, err = fmt.Fprintf(stdout, "geoip: installed %s from %s\n", *out, u)
		return err
	}
	if st, serr := os.Stat(*out); serr == nil && st.Size() > 0 {
		_, err = fmt.Fprintf(stdout, "geoip: download failed, keeping the old file (%v)\n", err)
		return err
	}
	return fmt.Errorf("geoip: download failed and no database present: %w", err)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
