package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/storage/clickhouse"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

func TestRetryConn(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	refused := fmt.Errorf("clickhouse migrate: up: %w", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")})
	ctx := context.Background()

	calls := 0
	err := retryConn(ctx, log, "x", time.Millisecond, time.Second, func(context.Context) error {
		if calls++; calls < 3 {
			return refused
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("recovering: err=%v calls=%d, want nil after 3", err, calls)
	}

	calls = 0
	bad := errors.New("migration 00007: syntax error")
	if err := retryConn(ctx, log, "x", time.Millisecond, time.Second, func(context.Context) error { calls++; return bad }); !errors.Is(err, bad) || calls != 1 {
		t.Fatalf("non-connection error: err=%v calls=%d, want it returned at once", err, calls)
	}

	calls = 0
	start := time.Now()
	if err := retryConn(ctx, log, "x", 10*time.Millisecond, 50*time.Millisecond, func(context.Context) error { calls++; return io.EOF }); !errors.Is(err, io.EOF) || calls < 2 || time.Since(start) > time.Second {
		t.Fatalf("budget: err=%v calls=%d after %s, want EOF after a few calls within the budget", err, calls, time.Since(start))
	}

	cctx, cancel := context.WithCancel(ctx)
	cancel()
	calls = 0
	if err := retryConn(cctx, log, "x", time.Hour, 2*time.Hour, func(context.Context) error { calls++; return refused }); !errors.Is(err, refused) || calls != 1 {
		t.Fatalf("cancelled: err=%v calls=%d, want the last error without waiting", err, calls)
	}
}

// The real drivers' errors for a closed port must classify as connection errors and not carry the password.
func TestIsConnErrDrivers(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // now refused
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for name, err := range map[string]error{
		"clickhouse": clickhouse.Migrate(ctx, "clickhouse://adnek:s3cretpw@"+addr+"/adnek"),
		"postgres":   postgres.Migrate(ctx, "postgres://adnek:s3cretpw@"+addr+"/adnek?sslmode=disable"),
	} {
		if !isConnErr(err) {
			t.Errorf("%s: isConnErr(%v) = false", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "s3cretpw") {
			t.Errorf("%s: error leaks the password: %v", name, err)
		}
	}
	if isConnErr(errors.New("auth failed")) || isConnErr(nil) {
		t.Error("isConnErr true for a non-connection error")
	}
}
