package fx

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

// DefaultURL is the ECB's daily reference rate file.
const DefaultURL = "https://www.ecb.europa.eu/stats/eurofxref/eurofxref-daily.xml"

// LockKey is the Postgres advisory lock key of the rate download ("adnekfx\x00"): one pod fetches.
const LockKey int64 = 0x61646e656b667800

// maxDocument caps the downloaded document (the daily file has about 2 KiB, the 90-day file 70 KiB).
const maxDocument = 256 << 10

// Store keeps the downloaded daily rates (Postgres).
type Store interface {
	TryAdvisoryLock(ctx context.Context, key int64) (unlock func(), ok bool, err error)
	FXRates(ctx context.Context) (map[time.Time]map[string]float64, error)
	SaveFXRates(ctx context.Context, days map[time.Time]map[string]float64) error
}

// Job keeps Rates current in the worker role: it loads the stored rates into Rates on start and every hour, and
// when the newest stored day is older than the ECB's latest publication, one pod (advisory lock) downloads URL and
// stores it. Now defaults to time.Now, Log to slog.Default.
type Job struct {
	Store Store
	HTTP  *http.Client // the SSRF-guarded client (egress.NewClient)
	URL   string       // "" = no download: embedded and stored rates only (air-gapped instances)
	Rates *Rates
	Log   *slog.Logger
	Now   func() time.Time
}

// Run loads the rates at once, then checks every hour until ctx is done. Errors are logged; the next check retries.
func (j *Job) Run(ctx context.Context) error {
	for {
		if err := j.RunOnce(ctx); err != nil && ctx.Err() == nil {
			j.log().Warn("exchange rate refresh failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Hour):
		}
	}
}

// RunOnce loads the stored rates, downloads the latest ones if they are due and this pod gets the lock, and
// replaces the table.
func (j *Job) RunOnce(ctx context.Context) error {
	stored, err := j.Store.FXRates(ctx)
	if err != nil {
		return err
	}
	if stored == nil {
		stored = Days{}
	}
	defer func() { j.Rates.set(stored) }()
	if j.URL == "" || !newest(stored).Before(Published(j.now())) {
		return nil
	}
	unlock, ok, err := j.Store.TryAdvisoryLock(ctx, LockKey)
	if err != nil || !ok {
		return err
	}
	defer unlock()
	days, err := j.fetch(ctx)
	if err != nil {
		return err
	}
	if err := j.Store.SaveFXRates(ctx, days); err != nil {
		return err
	}
	for d, r := range days {
		stored[d] = r
	}
	j.log().Info("exchange rates updated", "day", newest(days).Format(time.DateOnly))
	return nil
}

func (j *Job) fetch(ctx context.Context) (Days, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, j.URL, nil)
	if err != nil {
		return nil, fmt.Errorf("fx: download: %w", err)
	}
	resp, err := j.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fx: download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fx: download: status %d", resp.StatusCode)
	}
	return Parse(io.LimitReader(resp.Body, maxDocument))
}

// Published returns the day of the ECB's latest reference rates at now: they appear around 16:00 CET on working
// days, so before 15:00 UTC it is the previous working day.
// ponytail: TARGET holidays (1 January, Good Friday, Easter Monday, 1 May, 25 and 26 December) are not known, so
// the job asks hourly on such a day; harmless, the answer is the previous day's file.
func Published(now time.Time) time.Time {
	d := now.UTC()
	if d.Hour() < 15 {
		d = d.AddDate(0, 0, -1)
	}
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		d = d.AddDate(0, 0, -1)
	}
	return d.Truncate(24 * time.Hour)
}

func newest(days Days) time.Time {
	var t time.Time
	for d := range days {
		if d.After(t) {
			t = d
		}
	}
	return t
}

func (j *Job) now() time.Time {
	if j.Now != nil {
		return j.Now()
	}
	return time.Now()
}

func (j *Job) log() *slog.Logger {
	if j.Log != nil {
		return j.Log
	}
	return slog.Default()
}
