// Package export writes the raw data of every website and app to the organization's S3-compatible bucket, once per
// UTC day (docs/data-export.md): prefix/site=<id>/date=YYYY-MM-DD/events.ndjson.gz and visits.ndjson.gz. The job runs
// in the worker role on one pod at a time (a Postgres advisory lock), in system scope; the bucket's secret key is
// sealed with ADNEK_SECRET_KEY. Uploads go through the egress guard.
package export

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/clip"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/safe"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// LockKey is the Postgres advisory lock key of the export job ("adnekexp").
const LockKey int64 = 0x61646e656b657870

// Job timing: a UTC day is exported once it is closed plus readyAfter (visits end up to the session timeout after
// midnight, late events need their ingest), and retried hourly for lookback days.
const (
	readyAfter = 2 * time.Hour
	lookback   = 7
	keepRuns   = 30 * 24 * time.Hour
)

// ErrNotConfigured is returned for an org without a destination.
var ErrNotConfigured = errors.New("export: no destination")

// ErrUnavailable means the export cannot store secrets (no ADNEK_SECRET_KEY).
var ErrUnavailable = errors.New("data export needs ADNEK_SECRET_KEY (the bucket's secret key is stored encrypted)")

// InvalidError is a destination that fails validation; its message names the field.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

// Destination is an org's bucket (table export_destinations).
type Destination struct {
	OrgID        uint32
	Enabled      bool
	Endpoint     string // scheme://host[:port]
	Bucket       string
	Prefix       string // without leading or trailing "/"; "" = the bucket root
	Region       string
	AccessKeyID  string
	SecretSealed []byte // iam.Sealer; empty in SaveExportDestination = keep the stored one
	VisitorIDs   bool   // visitor-level export: visitor_id and user_id (only for sites whose visitor log is on)
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Run is the outcome of one website's or app's day (table export_runs).
type Run struct {
	OrgID, SiteID  uint32
	Day            time.Time // UTC midnight
	OK             bool
	Attempts       int
	Events, Visits int64
	Error          string
	FinishedAt     time.Time
}

// Store is the metadata side (Postgres). ExportDestinations, PruneExportRuns and the lock are used in system scope.
type Store interface {
	TryAdvisoryLock(ctx context.Context, key int64) (unlock func(), ok bool, err error)
	ExportDestination(ctx context.Context, orgID uint32) (Destination, error) // ErrNotConfigured
	SaveExportDestination(ctx context.Context, d Destination) (Destination, error)
	DeleteExportDestination(ctx context.Context, orgID uint32) error // ErrNotConfigured
	ExportDestinations(ctx context.Context) ([]Destination, error)   // enabled ones, every org
	ExportRuns(ctx context.Context, orgID uint32, since time.Time) ([]Run, error)
	SaveExportRun(ctx context.Context, r Run) error // upsert per site and day; attempts count up
	PruneExportRuns(ctx context.Context, before time.Time) error
	ListSitesByOrg(ctx context.Context, orgID uint32) ([]sites.Site, error)
}

// secretIn is the binding of an org's sealed secret access key (iam.SealedIn).
func secretIn(orgID uint32) string {
	return iam.SealedIn("export_destinations.secret_sealed", int64(orgID))
}

// Sealer seals and opens the secret access key (iam.Sealer).
type Sealer interface {
	Seal(plaintext []byte, binding string) ([]byte, error)
	Open(sealed []byte, binding string) ([]byte, error)
}

// Source reads the raw rows (semantic.Engine).
type Source interface {
	RawEvents(ctx context.Context, orgID, siteID uint32, q semantic.RawEventsQuery) (*semantic.RawEventPage, error)
	EachRawVisit(ctx context.Context, orgID, siteID uint32, day string, visitorIDs bool, fn func(semantic.RawVisit) error) (int, error)
}

// Service is the settings side used by the API: validation and sealing.
type Service struct {
	Store  Store
	Sealer Sealer // nil: unavailable (no ADNEK_SECRET_KEY)
	// PrivateHosts are the endpoint hosts (host or host:port, lower case) that may be on private addresses and use http
	// (ADNEK_EXPORT_ALLOWED_ENDPOINTS: an in-cluster MinIO); every other endpoint is https to public addresses only.
	PrivateHosts []string
	// AllowPrivate allows every endpoint on private addresses and over http (deprecated ADNEK_EXPORT_PRIVATE_ENDPOINTS:
	// any org admin can then reach the cluster network).
	AllowPrivate bool
}

// Private reports whether endpoint (scheme://host[:port]) may be on a private address and use http.
func (s *Service) Private(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	return s.AllowPrivate || slices.Contains(s.PrivateHosts, strings.ToLower(u.Host)) || slices.Contains(s.PrivateHosts, strings.ToLower(u.Hostname()))
}

// Input is a new or changed destination; an empty Secret keeps the stored one.
type Input struct {
	Enabled                          bool
	Endpoint, Bucket, Prefix, Region string
	AccessKeyID, Secret              string
	VisitorIDs                       bool
}

var (
	bucketRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	regionRe = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)
	prefixRe = regexp.MustCompile(`^[A-Za-z0-9!_.*'()/=-]*$`)
)

// Normalize validates in and returns it cleaned up (trimmed, default region, prefix without slashes at the ends).
func (s *Service) Normalize(in Input) (Input, error) {
	in.Endpoint, in.Bucket, in.Region = strings.TrimSpace(in.Endpoint), strings.TrimSpace(in.Bucket), strings.TrimSpace(in.Region)
	in.Prefix, in.AccessKeyID = strings.Trim(strings.TrimSpace(in.Prefix), "/"), strings.TrimSpace(in.AccessKeyID)
	if in.Region == "" {
		in.Region = "us-east-1"
	}
	u, err := url.Parse(in.Endpoint)
	switch {
	case err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "":
		return in, &InvalidError{"endpoint must be a URL like https://s3.eu-central-1.amazonaws.com, without a path"}
	case u.Scheme != "https" && !(u.Scheme == "http" && s.Private(in.Endpoint)):
		return in, &InvalidError{"endpoint must use https (http only for hosts in ADNEK_EXPORT_ALLOWED_ENDPOINTS)"}
	case !bucketRe.MatchString(in.Bucket) || strings.Contains(in.Bucket, ".."):
		return in, &InvalidError{"bucket must be a valid bucket name (3-63 lower-case letters, digits, dots and hyphens)"}
	case !regionRe.MatchString(in.Region):
		return in, &InvalidError{"region must look like eu-central-1"}
	case len(in.Prefix) > 512 || !prefixRe.MatchString(in.Prefix) || strings.Contains(in.Prefix, "//"):
		return in, &InvalidError{"prefix may use letters, digits and ! _ . * ' ( ) / = - only"}
	case in.AccessKeyID == "" || len(in.AccessKeyID) > 256:
		return in, &InvalidError{"access key id is required"}
	case len(in.Secret) > 256:
		return in, &InvalidError{"secret access key is too long"}
	}
	in.Endpoint = u.Scheme + "://" + u.Host
	return in, nil
}

// Get returns the org's destination (ErrNotConfigured) and its runs of the last lookback days.
func (s *Service) Get(ctx context.Context, orgID uint32) (Destination, []Run, error) {
	if s.Sealer == nil {
		return Destination{}, nil, ErrUnavailable
	}
	d, err := s.Store.ExportDestination(ctx, orgID)
	if err != nil {
		return d, nil, err
	}
	runs, err := s.Store.ExportRuns(ctx, orgID, time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -lookback-1))
	return d, runs, err
}

// Save validates in, seals a new secret and stores the destination. The first save needs a secret.
func (s *Service) Save(ctx context.Context, orgID uint32, in Input) (Destination, error) {
	if s.Sealer == nil {
		return Destination{}, ErrUnavailable
	}
	in, err := s.Normalize(in)
	if err != nil {
		return Destination{}, err
	}
	d := Destination{OrgID: orgID, Enabled: in.Enabled, Endpoint: in.Endpoint, Bucket: in.Bucket, Prefix: in.Prefix,
		Region: in.Region, AccessKeyID: in.AccessKeyID, VisitorIDs: in.VisitorIDs}
	if in.Secret != "" {
		if d.SecretSealed, err = s.Sealer.Seal([]byte(in.Secret), secretIn(orgID)); err != nil {
			return Destination{}, err
		}
	} else if _, err := s.Store.ExportDestination(ctx, orgID); errors.Is(err, ErrNotConfigured) {
		return Destination{}, &InvalidError{"secret access key is required"}
	} else if err != nil {
		return Destination{}, err
	}
	return s.Store.SaveExportDestination(ctx, d)
}

// Delete removes the org's destination; files already written stay in the bucket.
func (s *Service) Delete(ctx context.Context, orgID uint32) error {
	if s.Sealer == nil {
		return ErrUnavailable
	}
	return s.Store.DeleteExportDestination(ctx, orgID)
}

// ObjectKey is where a file of one site and day goes: prefix/site=<id>/date=YYYY-MM-DD/<name>.ndjson.gz.
func ObjectKey(prefix string, siteID uint32, day time.Time, name string) string {
	k := fmt.Sprintf("site=%d/date=%s/%s.ndjson.gz", siteID, day.Format(time.DateOnly), name)
	if prefix != "" {
		k = prefix + "/" + k
	}
	return k
}

// Job is the daily export scheduler. Now defaults to time.Now, Log to slog.Default.
type Job struct {
	Svc  *Service
	Data Source
	HTTP *http.Client // the egress-guarded client (internal/egress)
	// PrivateHTTP is the client for endpoints Svc.Private allows (private addresses too); nil: HTTP.
	PrivateHTTP *http.Client
	Log         *slog.Logger
	Now         func() time.Time
}

// Run checks a minute after start, then hourly, until ctx is done.
func (j *Job) Run(ctx context.Context) error {
	safe.Every(ctx, time.Minute, time.Hour, j.log(), "data export run", func(ctx context.Context) error {
		_, err := j.RunOnce(ctx)
		return err
	})
	return nil
}

// RunOnce exports every due day of every enabled destination. ran is false when another pod holds the lock. The first
// failing upload of a destination ends its turn (the bucket is likely unreachable or the key wrong); the next check
// retries.
func (j *Job) RunOnce(ctx context.Context) (ran bool, err error) {
	if j.Svc.Sealer == nil {
		return false, nil
	}
	unlock, ok, err := j.Svc.Store.TryAdvisoryLock(ctx, LockKey)
	if err != nil || !ok {
		return false, err
	}
	defer unlock()
	now := j.now()
	dests, err := j.Svc.Store.ExportDestinations(ctx)
	if err != nil {
		return true, err
	}
	for _, d := range dests {
		if err := j.destination(ctx, d, now); err != nil && ctx.Err() == nil {
			j.log().Warn("data export failed", "org", d.OrgID, "err", err)
		}
	}
	if err := j.Svc.Store.PruneExportRuns(ctx, now.Add(-keepRuns)); err != nil {
		j.log().Warn("data export: prune runs", "err", err)
	}
	return true, nil
}

// DueDays are the UTC days to export at now for a destination created at created: closed for readyAfter, within the
// last lookback days, from the day before the destination was created on. Oldest first.
func DueDays(now, created time.Time) []time.Time {
	now = now.UTC()
	first := now.Truncate(24*time.Hour).AddDate(0, 0, -lookback)
	if c := created.UTC().Truncate(24*time.Hour).AddDate(0, 0, -1); c.After(first) {
		first = c
	}
	var out []time.Time
	for d := first; !d.Add(24*time.Hour + readyAfter).After(now); d = d.AddDate(0, 0, 1) {
		out = append(out, d)
	}
	return out
}

func (j *Job) destination(ctx context.Context, d Destination, now time.Time) error {
	days := DueDays(now, d.CreatedAt)
	if len(days) == 0 {
		return nil
	}
	secret, err := j.Svc.Sealer.Open(d.SecretSealed, secretIn(d.OrgID))
	if err != nil {
		return fmt.Errorf("open secret: %w", err)
	}
	b := Bucket{Endpoint: d.Endpoint, Region: d.Region, Name: d.Bucket, AccessKey: d.AccessKeyID, Secret: string(secret), HTTP: j.HTTP}
	if j.PrivateHTTP != nil && j.Svc.Private(d.Endpoint) {
		b.HTTP = j.PrivateHTTP
	}
	list, err := j.Svc.Store.ListSitesByOrg(ctx, d.OrgID)
	if err != nil {
		return err
	}
	runs, err := j.Svc.Store.ExportRuns(ctx, d.OrgID, days[0])
	if err != nil {
		return err
	}
	done := map[string]bool{}
	for _, r := range runs {
		if r.OK {
			done[fmt.Sprint(r.SiteID, r.Day.Format(time.DateOnly))] = true
		}
	}
	for _, s := range list {
		if s.Kind == sites.KindGroup {
			continue // never tracked: its websites and apps are exported themselves
		}
		for _, day := range days {
			if done[fmt.Sprint(s.ID, day.Format(time.DateOnly))] {
				continue
			}
			r := Run{OrgID: d.OrgID, SiteID: s.ID, Day: day}
			r.Events, r.Visits, err = j.exportDay(ctx, b, d, s, day)
			r.OK = err == nil
			if err != nil {
				r.Error = clip.Bytes(err.Error(), 500)
			}
			if serr := j.Svc.Store.SaveExportRun(ctx, r); serr != nil {
				return serr
			}
			if err != nil {
				return fmt.Errorf("site %d day %s: %w", s.ID, day.Format(time.DateOnly), err)
			}
			j.log().Info("data export written", "org", d.OrgID, "site", s.ID, "day", day.Format(time.DateOnly),
				"events", r.Events, "visits", r.Visits)
		}
	}
	return nil
}

// exportDay writes the events and the visits file of one site and day.
// ponytail: each gzipped file is built in memory before its PUT (about 100 MB for a million events); switch to a
// multipart upload if single days get bigger than that.
func (j *Job) exportDay(ctx context.Context, b Bucket, d Destination, s sites.Site, day time.Time) (events, visits int64, err error) {
	visitorIDs := d.VisitorIDs && s.VisitorLogEnabled
	date := day.Format(time.DateOnly)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	enc := json.NewEncoder(gz)
	cursor := ""
	for {
		page, err := j.Data.RawEvents(ctx, d.OrgID, s.ID, semantic.RawEventsQuery{From: date, To: date, Cursor: cursor,
			Limit: semantic.RawMaxLimit, VisitorIDs: visitorIDs})
		if err != nil {
			return events, 0, fmt.Errorf("read events: %w", err)
		}
		for _, e := range page.Events {
			if err := enc.Encode(e); err != nil {
				return events, 0, err
			}
			events++
		}
		if cursor = page.NextCursor; cursor == "" {
			break
		}
	}
	if err := gz.Close(); err != nil {
		return events, 0, err
	}
	if err := b.Put(ctx, ObjectKey(d.Prefix, s.ID, day, "events"), buf.Bytes(), "application/gzip"); err != nil {
		return events, 0, fmt.Errorf("upload events: %w", err)
	}
	buf.Reset()
	gz.Reset(&buf)
	n, err := j.Data.EachRawVisit(ctx, d.OrgID, s.ID, date, visitorIDs, func(v semantic.RawVisit) error { return enc.Encode(v) })
	if err != nil {
		return events, int64(n), fmt.Errorf("read visits: %w", err)
	}
	if err := gz.Close(); err != nil {
		return events, int64(n), err
	}
	if err := b.Put(ctx, ObjectKey(d.Prefix, s.ID, day, "visits"), buf.Bytes(), "application/gzip"); err != nil {
		return events, int64(n), fmt.Errorf("upload visits: %w", err)
	}
	return events, int64(n), nil
}

func (j *Job) now() time.Time {
	if j.Now != nil {
		return j.Now().UTC()
	}
	return time.Now().UTC()
}

func (j *Job) log() *slog.Logger {
	if j.Log != nil {
		return j.Log
	}
	return slog.Default()
}
