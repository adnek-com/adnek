package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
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

// deadLetters counts, lists, replays or purges the queue's dead letters (poison messages). Needs ADNEK_NATS_URL: with
// embedded NATS, a running server owns the store, and it replays the dead letters at every start.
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
	if cfg.NATSURL == "" {
		return errors.New("dead letters: ADNEK_NATS_URL is not set; with embedded NATS the server replays them at every start (restart adnek)")
	}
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
	if *purge {
		n, err := queue.PurgeDeadLetters(ctx, js)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "purged %d dead letter(s)\n", n)
		return err
	}
	if *show {
		list, err := queue.ListDeadLetters(ctx, js)
		if err != nil {
			return err
		}
		for _, d := range list {
			if _, err := fmt.Fprintf(stdout, "%d\t%s\t%s\treplays=%d\t%s\n", d.Seq, d.Time.UTC().Format(time.RFC3339), d.Subject, d.Replays, d.Error); err != nil {
				return err
			}
		}
	}
	n, err := queue.DeadLetters(ctx, js)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%d dead letter(s)\n", n)
	return err
}
