package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/queue"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// repairSessions rebuilds the sessions rows of closed UTC days from the deduplicated events and makes the daily
// rollups recompute them.
func repairSessions(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("repair-sessions", stderr)
	from := fs.String("from", "", "first UTC day, YYYY-MM-DD")
	to := fs.String("to", "", "last UTC day, YYYY-MM-DD (default: from); must be before today")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *to == "" {
		*to = *from
	}
	f, ferr := time.Parse(time.DateOnly, *from)
	t, terr := time.Parse(time.DateOnly, *to)
	if ferr != nil || terr != nil || t.Before(f) {
		return fmt.Errorf("%w: --from and --to must be days YYYY-MM-DD, from <= to", errUsage)
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	db, err := clickhouse.Open(ctx, cfg.ClickHouseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	n, err := db.RepairSessions(ctx, f, t, time.Now())
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "repaired %d day(s); the rollup job recomputes them within minutes\n", n)
	return err
}

// deadLetters counts, lists, replays or purges the queue's dead letters (poison messages). With ADNEK_NATS_URL it
// talks to NATS. With embedded NATS (no port to dial) it asks the running server on the internal port
// (ADNEK_METRICS_ADDR, loopback only), so run it inside the container; the server replays them at every start.
func deadLetters(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("dead-letters", stderr)
	replay := fs.Bool("replay", false, "move the dead letters back into the event stream")
	show := fs.Bool("show", false, "list each dead letter: sequence, time, subject, replays and error")
	purge := fs.Bool("purge", false, "delete every dead letter (the events are lost)")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *replay && *purge {
		return fmt.Errorf("%w: --replay and --purge exclude each other", errUsage)
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	var (
		list     func() ([]queue.DeadLetter, error)
		purgeAll func() (uint64, error)
		count    func() (uint64, error)
	)
	if cfg.NATSURL == "" {
		if *replay {
			return errors.New("dead letters: with embedded NATS the server replays them at every start (restart adnek)")
		}
		_, port, err := net.SplitHostPort(cfg.MetricsAddr)
		if err != nil || port == "" {
			return errors.New("dead letters: set ADNEK_NATS_URL, or ADNEK_METRICS_ADDR with embedded NATS")
		}
		url := "http://" + net.JoinHostPort("127.0.0.1", port) + "/internal/dead-letters"
		list = func() (l []queue.DeadLetter, err error) { return l, internalCall(ctx, http.MethodGet, url, &l) }
		purgeAll = func() (uint64, error) {
			var res struct{ Purged uint64 }
			return res.Purged, internalCall(ctx, http.MethodDelete, url, &res)
		}
		count = func() (uint64, error) { l, err := list(); return uint64(len(l)), err }
	} else {
		nc, js, err := queue.Connect(cfg.NATSURL, slog.New(slog.NewTextHandler(stderr, nil)))
		if err != nil {
			return err
		}
		defer nc.Close()
		if *replay {
			n, err := queue.ReplayDeadLetters(ctx, js)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(stdout, "replayed %d dead letter(s)\n", n)
			return err
		}
		list = func() ([]queue.DeadLetter, error) { return queue.ListDeadLetters(ctx, js) }
		purgeAll = func() (uint64, error) { return queue.PurgeDeadLetters(ctx, js) }
		count = func() (uint64, error) { return queue.DeadLetters(ctx, js) }
	}
	if *purge {
		n, err := purgeAll()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "purged %d dead letter(s)\n", n)
		return err
	}
	if *show {
		l, err := list()
		if err != nil {
			return err
		}
		for _, d := range l {
			if _, err := fmt.Fprintf(stdout, "%d\t%s\t%s\treplays=%d\t%s\n", d.Seq, d.Time.UTC().Format(time.RFC3339), d.Subject, d.Replays, d.Error); err != nil {
				return err
			}
		}
		_, err = fmt.Fprintf(stdout, "%d dead letter(s)\n", len(l))
		return err
	}
	n, err := count()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%d dead letter(s)\n", n)
	return err
}

// internalCall sends method to the server's internal dead-letter endpoint and decodes its JSON answer into v.
func internalCall(ctx context.Context, method, url string, v any) error {
	req, err := http.NewRequestWithContext(ctx, method, url, nil) //nolint:gosec // G704: its own internal port on 127.0.0.1
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req) //nolint:gosec // G704: its own internal port on 127.0.0.1
	if err != nil {
		return fmt.Errorf("dead letters: is adnek running here? %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("dead letters: %s %s: %d %s", method, url, res.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(res.Body).Decode(v)
}
