package main

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"
)

// defaultGeoIPURL is DB-IP's free IP to City Lite database (CC BY 4.0); {month} becomes YYYY-MM.
const defaultGeoIPURL = "https://download.db-ip.com/free/dbip-city-lite-{month}.mmdb.gz"

// geoipCmd downloads the GeoIP database (the Helm chart's init container; the distroless image has no shell or wget).
// Like deploy/compose's geoip service: keep a file younger than 32 days, else try this month's file, then last
// month's (DB-IP publishes early in the month), and keep an existing file if both fail.
func geoipCmd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "download" { //nolint:gosec // G602 false positive: length checked first
		return fmt.Errorf("%w: adnek geoip download [--out FILE] [--url URL]", errUsage)
	}
	fs := newFlags("geoip download", stderr)
	out := fs.String("out", envOr("ADNEK_GEOIP_PATH", "dbip-city-lite.mmdb"), "target file")
	url := fs.String("url", defaultGeoIPURL, "download URL; {month} is replaced by YYYY-MM (this month, then last month); .gz is unpacked")
	if err := parse(fs, args[1:]); err != nil { //nolint:gosec // G602 false positive: len(args) >= 1 after the check above
		return err
	}
	if st, err := os.Stat(*out); err == nil && st.Size() > 0 && time.Since(st.ModTime()) < 32*24*time.Hour {
		_, err = fmt.Fprintf(stdout, "geoip: %s is up to date\n", *out)
		return err
	}
	var errs []error
	for _, u := range geoipURLs(*url, time.Now()) {
		err := downloadGeoIP(ctx, u, *out)
		if err == nil {
			_, err = fmt.Fprintf(stdout, "geoip: installed %s from %s\n", *out, u)
			return err
		}
		errs = append(errs, err)
	}
	if st, err := os.Stat(*out); err == nil && st.Size() > 0 {
		_, err = fmt.Fprintf(stdout, "geoip: download failed, keeping the old file (%v)\n", errors.Join(errs...))
		return err
	}
	return fmt.Errorf("geoip: download failed and no database present: %w", errors.Join(errs...))
}

// geoipURLs expands {month} to this month and the previous one (UTC); a URL without it is tried once.
func geoipURLs(tmpl string, now time.Time) []string {
	if !strings.Contains(tmpl, "{month}") {
		return []string{tmpl}
	}
	now = now.UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return []string{
		strings.ReplaceAll(tmpl, "{month}", first.Format("2006-01")),
		strings.ReplaceAll(tmpl, "{month}", first.AddDate(0, -1, 0).Format("2006-01")),
	}
}

// downloadGeoIP fetches url (gunzipping gzip content) into out via a temporary file and checks that it opens as MMDB.
func downloadGeoIP(ctx context.Context, url, out string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil) //nolint:gosec // G704: operator-configured download URL
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req) //nolint:gosec // G704: see above
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, res.Status)
	}
	body := bufio.NewReader(res.Body)
	var r io.Reader = body
	if magic, _ := body.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		zr, err := gzip.NewReader(body)
		if err != nil {
			return fmt.Errorf("%s: %w", url, err)
		}
		r = zr
	}
	tmp := out + ".tmp"
	f, err := os.Create(tmp) //nolint:gosec // operator-chosen path
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r) //nolint:gosec // G110: a trusted, operator-configured source; the volume's size limit bounds it
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		var db *maxminddb.Reader
		if db, err = maxminddb.Open(tmp); err == nil {
			err = db.Close()
		}
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("%s: %w", url, err)
	}
	return os.Rename(tmp, out)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
