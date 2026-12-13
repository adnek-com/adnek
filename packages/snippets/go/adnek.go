// Package adnek reports panics and errors of a net/http server to adnek (POST /api/v1/ingest/events with a secret
// ingest token). Standard library only; copy this file into your project. MIT licence.
//
//	ad := adnek.New("https://analytics.example.com", os.Getenv("ADNEK_TOKEN"), 1)
//	ad.Release, ad.Env = os.Getenv("GIT_SHA"), "production"
//	http.ListenAndServe(":8080", ad.Middleware(mux))
//	defer ad.Close() // sends what is queued
//
// Events are sent in the background in batches of up to 50 with a 2 s timeout; 429, 5xx and network errors are
// retried three times, a 400 drops only the invalid events. Capture never blocks or panics.
package adnek

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Client queues exception events and sends them from one goroutine.
type Client struct {
	Release    string // release of your code (max 64 characters)
	Env        string // environment, lower-case a-z 0-9 _ - (max 32), e.g. "production"
	TrustProxy bool   // behind your own proxy: visitor IP from the X-Forwarded-For entry it appended (the rightmost)
	ProxyHops  int    // with TrustProxy: proxies that append to X-Forwarded-For, e.g. 2 for CDN + load balancer; default 1
	URL        string // URL of errors outside a request; default http://<host name>/

	api, token string
	site       int
	http       *http.Client
	queue      chan map[string]any
	flush      chan chan struct{}
	closeOnce  sync.Once
}

// New starts a client for the website site of the adnek instance at endpoint (e.g. https://analytics.example.com).
func New(endpoint, token string, site int) *Client {
	host, _ := os.Hostname()
	c := &Client{
		URL:   "http://" + strings.ToLower(host) + "/",
		api:   strings.TrimSuffix(endpoint, "/") + "/api/v1/ingest/events",
		token: token,
		site:  site,
		http:  &http.Client{Timeout: 2 * time.Second},
		queue: make(chan map[string]any, 1000),
		flush: make(chan chan struct{}),
	}
	go c.run()
	return c
}

// Middleware reports a panic of next as an unhandled exception, then panics again so the server handles it as
// before (http.ErrAbortHandler is passed on unreported).
func (c *Client) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v != http.ErrAbortHandler {
					err, ok := v.(error)
					if !ok {
						err = panicError{v}
					}
					c.capture(r, err, false, debug.Stack(), nil)
				}
				panic(v)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type panicError struct{ v any }

func (p panicError) Error() string { return fmt.Sprint(p.v) }

// Capture queues err; r (may be nil) adds the request URL without query, the visitor's IP and User-Agent, so the
// error joins their visit. handled is false for an error your code did not handle. props: context such as
// {"status": "500"} (max 30, values cut to 256 characters), never personal data.
func (c *Client) Capture(r *http.Request, err error, handled bool, props map[string]string) {
	c.capture(r, err, handled, debug.Stack(), props)
}

func (c *Client) capture(r *http.Request, err error, handled bool, stack []byte, props map[string]string) {
	if err == nil {
		return
	}
	p := map[string]string{}
	for k, v := range props {
		if len(p) < 30 {
			p[k] = cut(v, 256)
		}
	}
	name := "panic"
	var pe panicError
	if !errors.As(err, &pe) {
		name = strings.TrimPrefix(fmt.Sprintf("%T", err), "*")
	}
	p["message"] = cut(err.Error(), 256)
	p["fatal"] = "0"
	if !handled {
		p["fatal"] = "1"
	}
	ev := map[string]any{
		"site": c.site, "type": "exception", "name": cut(name, 200), "props": p,
		"stack": cut(string(stack), 16<<10), "url": c.URL, "ts": time.Now().UnixMilli(),
		"eid": uuid4(), // kept across retries: the server stores the event once
	}
	if c.Release != "" {
		ev["release"] = cut(c.Release, 64)
	}
	if c.Env != "" {
		ev["env"] = cut(strings.ToLower(c.Env), 32)
	}
	if r != nil {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		ev["url"] = scheme + "://" + r.Host + r.URL.Path
		ip, _, splitErr := net.SplitHostPort(r.RemoteAddr)
		if splitErr != nil {
			ip = r.RemoteAddr
		}
		// Entries left of the ones the trusted proxies appended come from the client and can be forged.
		fwd := strings.FieldsFunc(strings.Join(r.Header.Values("X-Forwarded-For"), ","), func(r rune) bool {
			return r == ',' || r == ' ' || r == '\t'
		})
		if c.TrustProxy && len(fwd) > 0 {
			ip = fwd[max(0, len(fwd)-max(c.ProxyHops, 1))]
		}
		ev["ip"], ev["ua"] = ip, r.UserAgent()
		if r.Header.Get("DNT") == "1" || r.Header.Get("Sec-GPC") == "1" {
			ev["dnt"] = true // honoured as in the browser
		}
		if _, route, ok := strings.Cut(r.Pattern, " "); ok { // "GET /users/{id}"
			ev["route"] = cut(route, 200)
		} else if r.Pattern != "" {
			ev["route"] = cut(r.Pattern, 200)
		}
	}
	select {
	case c.queue <- ev:
	default: // the endpoint is down or slow: drop rather than block
	}
}

// Close sends what is queued (waiting at most 10 s) and stops the client.
func (c *Client) Close() {
	c.closeOnce.Do(func() {
		done := make(chan struct{})
		select {
		case c.flush <- done:
			select {
			case <-done:
			case <-time.After(10 * time.Second):
			}
		case <-time.After(10 * time.Second):
		}
	})
}

func (c *Client) run() {
	var batch []map[string]any
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	send := func() {
		for len(batch) > 0 {
			n := min(len(batch), 50)
			c.post(batch[:n])
			batch = batch[n:]
		}
	}
	for {
		select {
		case ev := <-c.queue:
			if batch = append(batch, ev); len(batch) >= 50 {
				send()
			}
		case <-tick.C:
			send()
		case done := <-c.flush:
			for len(c.queue) > 0 {
				batch = append(batch, <-c.queue)
			}
			send()
			close(done)
			return
		}
	}
}

// post sends one batch: retries 429, 5xx and network errors (Retry-After, else 1, 2, 4 s), drops the invalid events
// of a 400 and resends the rest, splits a 413 in halves.
func (c *Client) post(batch []map[string]any) {
	for attempt := 0; attempt <= 3 && len(batch) > 0; attempt++ {
		body, err := json.Marshal(batch)
		if err != nil {
			return
		}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, c.api, bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Content-Type", "application/json")
		wait := time.Second << attempt
		if res, err := c.http.Do(req); err == nil {
			var problem struct {
				Invalid []struct{ Index int } `json:"invalid"`
			}
			_ = json.NewDecoder(res.Body).Decode(&problem)
			_ = res.Body.Close()
			switch {
			case res.StatusCode == http.StatusRequestEntityTooLarge && len(batch) > 1:
				h := len(batch) / 2 // too large: send each half (a single event that is still too large is dropped)
				c.post(batch[:h])
				c.post(batch[h:])
				return
			case res.StatusCode == http.StatusBadRequest && len(problem.Invalid) > 0:
				bad := map[int]bool{}
				for _, i := range problem.Invalid {
					bad[i.Index] = true
				}
				var rest []map[string]any
				for i, ev := range batch {
					if !bad[i] {
						rest = append(rest, ev)
					}
				}
				if len(rest) == len(batch) {
					return
				}
				batch = rest
				attempt--
				continue
			case res.StatusCode != http.StatusTooManyRequests && res.StatusCode < 500:
				return // accepted, or rejected for good (400, 401, 413 of one event)
			}
			if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil {
				wait = time.Duration(min(s, 60)) * time.Second
			}
		}
		if attempt < 3 {
			time.Sleep(wait)
		}
	}
}

func uuid4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8Start(s[n]) {
		n--
	}
	return s[:n]
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }
