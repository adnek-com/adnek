package main

// adnek import-logs: sends a server access log to POST /api/v1/ingest/logs in chunks (docs/tracking/server-logs.md).
// Parsing, bot classification and everything that touches IP addresses happen on the server, in the collector.

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/collector"
)

const importLogsSynopsis = `import-logs [--site 1] [--format auto|combined|common|vhost_combined|cloudfront|"FORMAT"] [--pageviews=false] [--scheme https] [--exclude /admin/,/internal/] FILE|-`

// importChunk is the size of one request; importAttempts bound the retries of one chunk (503, 429, network).
var (
	importChunk    = 4 << 20
	importAttempts = 3
	importBackoff  = 2 * time.Second
)

func importLogsCmd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := clientFlags("import-logs", importLogsSynopsis, stderr)
	site := fs.Uint("site", 0, "site id; default: every website the token may ingest into, matched by the host in each line")
	format := fs.String("format", "auto", "log format: auto, combined, common, vhost_combined, cloudfront, or an nginx ($remote_addr …) or Apache (%h …) format string")
	pageviews := fs.Bool("pageviews", true, "turn people's requests into pageviews (false: only bot hits, e.g. when the site runs the tracker)")
	scheme := fs.String("scheme", "https", "scheme of the page URLs when the log does not say: http or https")
	exclude := fs.String("exclude", "", "comma-separated path prefixes that are never pageviews (besides /api/, static files, ...)")
	if err := fs.Parse(args); err != nil { // one positional FILE, so not clientParse
		if errors.Is(err, flag.ErrHelp) {
			return errHelpShown
		}
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("%w: import-logs needs one FILE (or - for stdin)", errUsage)
	}
	in := stdin
	if name := fs.Arg(0); name != "-" {
		f, err := os.Open(name) //nolint:gosec // G304: the file the user named
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	br := bufio.NewReaderSize(in, 1<<20)
	if magic, _ := br.Peek(2); bytes.Equal(magic, []byte{0x1f, 0x8b}) { // .gz: chunked uncompressed, sent gzipped
		gz, err := gzip.NewReader(br)
		if err != nil {
			return err
		}
		br = bufio.NewReaderSize(gz, 1<<20)
	}
	c, err := loadClient()
	if err != nil {
		return err
	}
	q := url.Values{"format": {*format}, "pageviews": {strconv.FormatBool(*pageviews)}, "scheme": {*scheme}}
	if *site != 0 {
		q.Set("site", strconv.FormatUint(uint64(*site), 10))
	}
	if *exclude != "" {
		q.Set("exclude", *exclude)
	}
	path := collector.PathIngestLogs + "?" + q.Encode()

	total := collector.IngestResult{Skipped: map[string]int{}}
	var chunk bytes.Buffer
	var fields string // the W3C #Fields line, repeated at the start of every chunk
	data := false     // the chunk holds a log line (not only directives)
	send := func() error {
		if !data {
			return nil
		}
		data = false
		res, err := c.postLog(ctx, path, chunk.Bytes())
		if err != nil {
			return err
		}
		total.Lines += res.Lines
		total.Pageviews += res.Pageviews
		total.BotHits += res.BotHits
		for k, n := range res.Skipped {
			total.Skipped[k] += n
		}
		chunk.Reset()
		if fields != "" {
			chunk.WriteString(fields)
		}
		return nil
	}
	for {
		line, err := br.ReadString('\n')
		if strings.HasPrefix(line, "#Fields:") {
			if err := send(); err != nil {
				return err
			}
			fields = strings.TrimRight(line, "\r\n") + "\n"
			chunk.Reset()
			chunk.WriteString(fields)
		} else if line != "" {
			data = data || !strings.HasPrefix(line, "#")
			chunk.WriteString(line)
			if !strings.HasSuffix(line, "\n") {
				chunk.WriteByte('\n')
			}
			if chunk.Len() >= importChunk {
				if err := send(); err != nil {
					return err
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if err := send(); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "lines: %d\npageviews: %d\nbot hits: %d\n", total.Lines, total.Pageviews, total.BotHits)
	keys := make([]string, 0, len(total.Skipped))
	for k := range total.Skipped {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		_, _ = fmt.Fprintf(stdout, "skipped %s: %d\n", k, total.Skipped[k])
	}
	return nil
}

// postLog sends one chunk (gzipped) and decodes the summary; it retries 429, 503 and network errors.
func (c *client) postLog(ctx context.Context, path string, chunk []byte) (collector.IngestResult, error) {
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(chunk)
	_ = zw.Close()
	hc := &http.Client{Timeout: 20 * time.Minute} // the server processes a chunk before it answers
	var lastErr error
	for attempt := range importAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return collector.IngestResult{}, ctx.Err()
			case <-time.After(importBackoff << (attempt - 1)):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(gz.Bytes())) //nolint:gosec // G704: the server the user configured
		if err != nil {
			return collector.IngestResult{}, &exitError{2, fmt.Sprintf("invalid URL %q: %v", c.base, err)}
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("User-Agent", c.ua)
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("Content-Encoding", "gzip")
		res, err := hc.Do(req) //nolint:gosec // G704: the server the user configured
		if err != nil {
			lastErr = err
			continue
		}
		b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		_ = res.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		if res.StatusCode == http.StatusServiceUnavailable || res.StatusCode == http.StatusTooManyRequests {
			lastErr = apiError(res, b)
			continue
		}
		if res.StatusCode/100 != 2 {
			return collector.IngestResult{}, apiError(res, b)
		}
		var out collector.IngestResult
		if err := json.Unmarshal(b, &out); err != nil {
			return out, fmt.Errorf("unexpected response from %s: %w", collector.PathIngestLogs, err)
		}
		return out, nil
	}
	return collector.IngestResult{}, lastErr
}
