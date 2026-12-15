package collector

import (
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// Drop diagnostics (docs/tracking/README.md#troubleshooting): every drop also counts per site and reason for the last
// hour, so Settings › Tracking can say why no data arrives ("9 × Do Not Track"); nothing about the visitor is kept
// (no IP, no user agent, no URL). In debug mode (the request URL has adnek_debug=1, which the tracker adds with
// data-debug="true" or ?adnek_debug=1 on the page) the response names the request's own drop reasons in
// X-Adnek-Drop, and nothing else.
//
// With Valkey (ADNEK_VALKEY_URL) the counts are flushed there every few seconds, so the api process sees the counts
// of every collector replica. Without it they live in this process only: the drops endpoint then answers in a
// process that also runs the collector (ADNEK_ROLES all or api+collector) and is off elsewhere (app.go).
// ponytail: counts lost on restart and unflushed counts of a crashed replica; persist them if anyone needs history.

const (
	dropWindow     = time.Hour
	dropFlushDelay = 5 * time.Second
	debugParam     = "adnek_debug"
	dropHeader     = "X-Adnek-Drop"
)

// User id reasons: the event is kept, only its user id is dropped (U-05). Not part of the dropped totals.
const (
	UIDNoConsent = "uid_no_consent"
	UIDDisabled  = "uid_disabled"
	UIDNoKey     = "uid_no_key"
)

type dropKey struct {
	site   uint32
	minute int64 // Unix minute
	reason string
}

type dropLog struct {
	mu        sync.Mutex
	counts    map[dropKey]int64 // the last hour, per minute (local view)
	pending   map[dropKey]int64 // not yet flushed to Valkey
	scheduled bool              // a flush is scheduled
	pruned    int64             // minute of the last prune
}

var drops = &dropLog{counts: map[dropKey]int64{}, pending: map[dropKey]int64{}}

var dropNow = time.Now // tests

func (d *dropLog) add(site uint32, reason string, n int) {
	if site == 0 || n <= 0 {
		return
	}
	m := dropNow().Unix() / 60
	k := dropKey{site, m, reason}
	d.mu.Lock()
	defer d.mu.Unlock()
	if m != d.pruned { // once a minute: forget what left the window
		d.pruned = m
		for k := range d.counts {
			if k.minute <= m-60 {
				delete(d.counts, k)
			}
		}
	}
	d.counts[k] += int64(n)
	if iam.SharedCounts() {
		d.pending[k] += int64(n)
		if !d.scheduled {
			d.scheduled = true
			time.AfterFunc(dropFlushDelay, d.flush)
		}
	}
}

// flush writes the pending counts to Valkey; on an error they are kept for the next flush.
func (d *dropLog) flush() {
	d.mu.Lock()
	pending := d.pending
	d.pending, d.scheduled = map[dropKey]int64{}, false
	d.mu.Unlock()
	byKey := map[string]map[string]int64{}
	for k, n := range pending {
		key := sharedDropKey(k.site, k.minute)
		if byKey[key] == nil {
			byKey[key] = map[string]int64{}
		}
		byKey[key][k.reason] += n
	}
	for key, n := range byKey {
		if err := iam.AddSharedCounts(key, n, dropWindow+time.Minute); err != nil {
			d.mu.Lock()
			for k, v := range pending {
				if sharedDropKey(k.site, k.minute) == key {
					d.pending[k] += v
				}
			}
			if !d.scheduled {
				d.scheduled = true
				time.AfterFunc(dropFlushDelay, d.flush)
			}
			d.mu.Unlock()
		}
	}
}

func sharedDropKey(site uint32, minute int64) string {
	return fmt.Sprintf("adnek:drops:%d:%d", site, minute)
}

// RecentDrops returns the events of site dropped in the last hour by reason (plus the uid_* reasons of kept events
// whose user id was dropped): from Valkey when configured (every replica's flushed counts plus this process's
// unflushed ones), else this process's counts.
func RecentDrops(site uint32) (map[string]int64, error) {
	now := dropNow().Unix() / 60
	out := map[string]int64{}
	drops.mu.Lock()
	local := drops.counts
	if iam.SharedCounts() {
		local = drops.pending
	}
	for k, n := range local {
		if k.site == site && k.minute > now-60 {
			out[k.reason] += n
		}
	}
	drops.mu.Unlock()
	if !iam.SharedCounts() {
		return out, nil
	}
	keys := make([]string, 0, 60)
	for m := now - 59; m <= now; m++ {
		keys = append(keys, sharedDropKey(site, m))
	}
	hashes, err := iam.ReadSharedCounts(keys)
	if err != nil {
		return nil, err
	}
	for _, h := range hashes {
		for reason, n := range h {
			out[reason] += n
		}
	}
	return out, nil
}

// recordDrop counts n events of site dropped for reason and, in debug mode, names reason in the response.
func recordDrop(w http.ResponseWriter, r *http.Request, site uint32, reason string, n int) {
	drops.add(site, reason, n)
	if r.URL.Query().Get(debugParam) != "1" {
		return
	}
	h := w.Header()
	h.Set("Access-Control-Expose-Headers", dropHeader)
	reasons := strings.Split(h.Get(dropHeader), ", ")
	if !slices.Contains(reasons, reason) {
		h.Set(dropHeader, strings.Trim(strings.Join(append(reasons, reason), ", "), ", "))
	}
}

// recordDrops is recordDrop for every event of ps (a dropped request).
func recordDrops(w http.ResponseWriter, r *http.Request, ps []payload, reason string) {
	for _, p := range ps {
		recordDrop(w, r, p.Site, reason, 1)
	}
}

// recordEarly is recordDrop for a request dropped before its body was read (bot, opt-out): it reads the body to find
// the sites (known sites only, so random ids cannot grow the counts; a site in the trash counts as site_deleted).
func (c *Collector) recordEarly(w http.ResponseWriter, r *http.Request, reason string) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		return
	}
	ps, _ := decode(body)
	for _, p := range ps {
		if _, ok := c.o.Sites.Lookup(r.Context(), p.Site); ok {
			recordDrop(w, r, p.Site, reason, 1)
		} else if c.trashed(p.Site) {
			recordDrop(w, r, p.Site, "site_deleted", 1)
		}
	}
	if strings.HasPrefix(reason, "bot_") {
		c.storeBotHits(r, ps) // bots.go
	}
}

// recordUserID counts an event that keeps no user id although it sent one (kept is userID's result), by why.
func recordUserID(w http.ResponseWriter, r *http.Request, key []byte, p payload, priv sites.Privacy, kept string) {
	if kept != "" || strings.TrimSpace(p.UID) == "" {
		return
	}
	switch {
	case !p.Consent:
		recordDrop(w, r, p.Site, UIDNoConsent, 1)
	case !priv.UserIDEnabled:
		recordDrop(w, r, p.Site, UIDDisabled, 1)
	case len(key) == 0:
		recordDrop(w, r, p.Site, UIDNoKey, 1)
	}
}
