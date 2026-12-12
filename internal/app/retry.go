package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"time"
)

// Start-up retry budget for the migrations: a database container can pass its healthcheck and still refuse
// connections for a moment (ClickHouse's entrypoint restarts its init server; a restarted Postgres).
const (
	retryFirstDelay = 500 * time.Millisecond
	retryMaxDelay   = 8 * time.Second
	retryBudget     = 60 * time.Second
)

// retryConn calls fn until it succeeds, fails with an error other than a connection error, ctx is done or the next
// attempt would start after budget. The delay starts at first and doubles up to retryMaxDelay.
func retryConn(ctx context.Context, log *slog.Logger, db string, first, budget time.Duration, fn func(context.Context) error) error {
	deadline := time.Now().Add(budget)
	delay := first
	for attempt := 1; ; attempt++ {
		err := fn(ctx)
		if err == nil || !isConnErr(err) || time.Now().Add(delay).After(deadline) {
			return err
		}
		// Driver errors name host:port and user, never the password (pgx redacts it, ClickHouse dial errors omit it).
		log.Warn("database not reachable yet, retrying", "db", db, "attempt", attempt, "retry_in", delay, "err", err)
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
		delay = min(delay*2, retryMaxDelay)
	}
}

// isConnErr reports transient connection failures: refused/reset/timeout/DNS (all net.Error) and a peer that
// closed the connection mid-handshake (EOF).
func isConnErr(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}
