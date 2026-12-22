package enrich

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"
)

// DefaultGeoIPURL is DB-IP's free IP to City Lite database (CC BY 4.0); {month} becomes YYYY-MM.
const DefaultGeoIPURL = "https://download.db-ip.com/free/dbip-city-lite-{month}.mmdb.gz"

// GeoIPMaxAge is how old a downloaded file may get before it is fetched again. A {month} download is dated the
// first of its month, so this month's file replaces it on the 2nd or 3rd of the next (DB-IP publishes early in the
// month), and a fallback to last month's file is retried within days.
const GeoIPMaxAge = 32 * 24 * time.Hour

// GeoIPFresh reports whether path holds a database younger than GeoIPMaxAge.
func GeoIPFresh(path string, now time.Time) bool {
	st, err := os.Stat(path)
	return err == nil && st.Size() > 0 && now.Sub(st.ModTime()) < GeoIPMaxAge
}

// GeoIPURLs expands {month} to this month and the previous one (UTC), each with the first day of that month; a URL
// without it is tried once, dated now.
func GeoIPURLs(tmpl string, now time.Time) (urls []string, dates []time.Time) {
	if !strings.Contains(tmpl, "{month}") {
		return []string{tmpl}, []time.Time{now}
	}
	now = now.UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	for _, m := range []time.Time{first, first.AddDate(0, -1, 0)} {
		urls = append(urls, strings.ReplaceAll(tmpl, "{month}", m.Format("2006-01")))
		dates = append(dates, m)
	}
	return urls, dates
}

// FetchGeoIP downloads the database from tmpl (this month's file, then last month's) into out and returns the URL
// it came from. On failure out is left as it was.
func FetchGeoIP(ctx context.Context, tmpl, out string, now time.Time) (string, error) {
	urls, dates := GeoIPURLs(tmpl, now)
	var errs []error
	for i, u := range urls {
		err := downloadGeoIP(ctx, u, out, dates[i])
		if err == nil {
			return redactURL(u), nil
		}
		errs = append(errs, err)
	}
	return "", errors.Join(errs...)
}

// redactURL is a download URL fit for logs and errors: without its query, fragment and user info, which may carry a
// license key (MaxMind's license_key=, ipinfo's token=).
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "(invalid URL)"
	}
	u.User, u.RawQuery, u.Fragment, u.ForceQuery = nil, "", "", false
	return u.String()
}

// maxGeoIPBytes bounds a downloaded (unpacked) database: city databases are a few hundred MB, a gzip bomb stops here.
const maxGeoIPBytes = 2 << 30

// geoIPClient follows at most 5 redirects and never from https to http (a mirror could otherwise downgrade).
var geoIPClient = &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return errors.New("redirect leaves https")
	}
	return nil
}}

// downloadGeoIP fetches src (gunzipping gzip content) into out via a temporary file, checks that it opens as MMDB
// and dates it. Errors name the URL without its query (redactURL).
func downloadGeoIP(ctx context.Context, src, out string, date time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	safe := redactURL(src)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil) //nolint:gosec // G704: operator-configured download URL (a mirror may be internal)
	if err != nil {
		return fmt.Errorf("%s: invalid URL", safe)
	}
	res, err := geoIPClient.Do(req) //nolint:gosec // G704: see above
	if err != nil {
		if ue := (*url.Error)(nil); errors.As(err, &ue) {
			ue.URL = safe // net/http names the full URL
		}
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", safe, res.Status)
	}
	body := bufio.NewReader(res.Body)
	var r io.Reader = body
	if magic, _ := body.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		zr, err := gzip.NewReader(body)
		if err != nil {
			return fmt.Errorf("%s: %w", safe, err)
		}
		r = zr
	}
	tmp := out + ".tmp"
	f, err := os.Create(tmp) //nolint:gosec // operator-chosen path
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, maxGeoIPBytes+1))
	if err == nil && n > maxGeoIPBytes {
		err = fmt.Errorf("larger than %d bytes", maxGeoIPBytes)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		var db *maxminddb.Reader
		if db, err = maxminddb.Open(tmp); err == nil {
			err = db.Close()
		}
	}
	if err == nil {
		err = os.Chtimes(tmp, date, date)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("%s: %w", safe, err)
	}
	return os.Rename(tmp, out)
}

// LoadGeoIP opens the MMDB file at path and uses it for every later Enrich; the previous database is closed.
func (e *Enricher) LoadGeoIP(path string) error {
	db, err := maxminddb.Open(path)
	if err != nil {
		return fmt.Errorf("open geoip db: %w", err)
	}
	e.geoMu.Lock()
	old := e.geo
	e.geo = db
	e.geoMu.Unlock()
	if old != nil {
		return old.Close()
	}
	return nil
}

// KeepGeoIP keeps the database at path current from url (ADNEK_GEOIP_URL) until ctx ends: it loads a fresh file at
// once, else downloads one (the worker runs without geo until then), and fetches the next month's file when the
// current one is older than GeoIPMaxAge. While there is nothing fresh to load it tries again every hour; a failed
// refresh keeps the loaded database.
func (e *Enricher) KeepGeoIP(ctx context.Context, url, path string, log *slog.Logger) {
	loaded := time.Time{} // modification time of the loaded file
	for {
		now := time.Now()
		if !GeoIPFresh(path, now) {
			if u, err := FetchGeoIP(ctx, url, path, now); err != nil {
				log.Warn("geoip: download failed, next try in an hour", "loaded", !loaded.IsZero(), "err", err)
			} else {
				log.Info("geoip: downloaded", "url", u)
			}
		}
		if st, err := os.Stat(path); err == nil && GeoIPFresh(path, now) && !st.ModTime().Equal(loaded) {
			if err := e.LoadGeoIP(path); err != nil {
				log.Warn("geoip: cannot open the database", "path", path, "err", err)
			} else {
				loaded = st.ModTime()
				log.Info("geoip: database loaded", "path", path, "dated", loaded.UTC().Format(time.DateOnly))
			}
		}
		wait := time.Hour
		if !loaded.IsZero() && GeoIPFresh(path, now) {
			wait = max(time.Hour, GeoIPMaxAge-now.Sub(loaded))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
