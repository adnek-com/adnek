package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"
)

// healthcheck probes the local server's /readyz (for container HEALTHCHECKs in images without a shell or curl).
// It reads only ADNEK_HTTP_ADDR, so it works without the rest of the configuration.
func healthcheck(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := parse(fs, args); err != nil {
		return err
	}
	addr := os.Getenv("ADNEK_HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	return probe(ctx, readyzURL(addr))
}

// readyzURL maps a listen address (":8080", "0.0.0.0:8080", "[::]:8080") to its loopback /readyz URL.
func readyzURL(listen string) string {
	_, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		port = "8080"
	}
	return "http://" + net.JoinHostPort("127.0.0.1", port) + "/readyz"
}

func probe(ctx context.Context, url string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil) //nolint:gosec // G704: probes its own /readyz on 127.0.0.1
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req) //nolint:gosec // G704: probes its own /readyz on 127.0.0.1
	if err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: %s returned %d", url, res.StatusCode)
	}
	return nil
}
