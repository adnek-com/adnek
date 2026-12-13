// Package session assigns visits: a visitor keeps its session while it is active and gets a new
// one after `timeout` of inactivity in event time (sliding expiry) or when it arrives with a different
// campaign. Each session stores the attribution of its first event, so every event of a visit shares it.
package session

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/valkey-io/valkey-go"
)

var (
	storeBytes = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "adnek_session_store_bytes",
		Help: "Estimated heap bytes of the in-memory session store (live visits).",
	})
	evictedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "adnek_session_evicted_total",
		Help: "Live visits evicted early from the full in-memory session store (their next event starts a new visit).",
	})
)

// Attribution holds the visit-level fields taken from the first event of a session: traffic source,
// entry page, geo, device and app context.
type Attribution struct {
	Channel      string `json:"ch,omitempty"`
	Referrer     string `json:"ref,omitempty"`
	ReferrerHost string `json:"rh,omitempty"`
	UTMSource    string `json:"us,omitempty"`
	UTMMedium    string `json:"um,omitempty"`
	UTMCampaign  string `json:"uc,omitempty"`
	UTMTerm      string `json:"ut,omitempty"`
	UTMContent   string `json:"uo,omitempty"`
	EntryPath    string `json:"ep,omitempty"`

	Country        string `json:"co,omitempty"`
	Region         string `json:"rg,omitempty"`
	City           string `json:"ci,omitempty"`
	DeviceType     string `json:"dt,omitempty"`
	OS             string `json:"os,omitempty"`
	OSVersion      string `json:"ov,omitempty"`
	Browser        string `json:"br,omitempty"`
	BrowserVersion string `json:"bv,omitempty"`
	Screen         string `json:"sc,omitempty"`
	Language       string `json:"la,omitempty"`
	DeviceModel    string `json:"dm,omitempty"`
	AppVersion     string `json:"av,omitempty"`
	AppBuild       string `json:"ab,omitempty"`
	Platform       string `json:"pf,omitempty"`
}

// newCampaign reports whether an event with attribution a starts a new visit over the stored one:
// it carries campaign params (utm_source or utm_campaign) that differ from the stored ones.
func (a Attribution) newCampaign(stored Attribution) bool {
	return (a.UTMSource != "" || a.UTMCampaign != "") &&
		(a.UTMSource != stored.UTMSource || a.UTMCampaign != stored.UTMCampaign)
}

// Session is a live visit and its stored attribution.
type Session struct {
	ID          uint64 `json:"id"`
	Attribution `json:"attribution"`
}

// Store returns the live session for a visitor's event at time at (sliding timeout) with its stored
// attribution, or starts a new one that stores first. An event older than the live session's latest
// event by more than the timeout belongs to an earlier visit and gets its own session.
type Store interface {
	Session(ctx context.Context, siteID uint32, visitorID uint64, at time.Time, first Attribution) (Session, error)
	// Adopt gives visitor to a copy of visitor from's live visit at time at, unless to has a live visit of its own
	// (alias.go: a visit that started cookieless continues after consent).
	Adopt(ctx context.Context, siteID uint32, from, to uint64, at time.Time) error
	// Live returns the visitor's visit that is live at time at without starting one or extending it; ok is false when
	// there is none (passive events that never open a visit, such as exceptions, design errors §5.3).
	Live(ctx context.Context, siteID uint32, visitorID uint64, at time.Time) (s Session, ok bool, err error)
}

// newID returns a random non-zero session id.
func newID() uint64 {
	var b [8]byte
	for {
		_, _ = rand.Read(b[:]) // never fails (Go 1.24+)
		if id := binary.BigEndian.Uint64(b[:]); id != 0 {
			return id
		}
	}
}

type memKey struct {
	site    uint32
	visitor uint64
}

// memEntry is one live visit, kept small (48 bytes per map slot): the latest event time as Unix ns and
// the attribution packed into one string that references nothing of the event it came from.
type memEntry struct {
	id   uint64
	last int64
	attr string
}

// fields lists the attribution's fields in pack order.
func (a *Attribution) fields() [23]*string {
	return [...]*string{&a.Channel, &a.Referrer, &a.ReferrerHost, &a.UTMSource, &a.UTMMedium, &a.UTMCampaign,
		&a.UTMTerm, &a.UTMContent, &a.EntryPath, &a.Country, &a.Region, &a.City, &a.DeviceType, &a.OS,
		&a.OSVersion, &a.Browser, &a.BrowserVersion, &a.Screen, &a.Language, &a.DeviceModel,
		&a.AppVersion, &a.AppBuild, &a.Platform}
}

// attrCaps are the byte limits of the stored copies, in fields() order: the session store (memory or Valkey) keeps
// only bounded copies, so visitor-supplied referrers, paths and UTM values cannot inflate it. Events of the visit
// carry the bounded copies too.
var attrCaps = [23]int{32, 256, 253, 256, 256, 256, 256, 256, 512, 8, 128, 128, 32, 64, 64, 64, 64, 11, 35, 64, 32, 32, 8}

// bounded returns a with every field cut to its attrCaps limit (at a rune boundary).
func (a Attribution) bounded() Attribution {
	for i, f := range a.fields() {
		*f = truncate(*f, attrCaps[i])
	}
	return a
}

// truncate cuts s to at most n bytes without splitting a UTF-8 sequence.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// pack encodes a as length-prefixed (uvarint) fields in one string.
func pack(a Attribution) string {
	n := 0
	for _, f := range a.fields() {
		n += len(*f) + 2
	}
	b := make([]byte, 0, n)
	for _, f := range a.fields() {
		b = binary.AppendUvarint(b, uint64(len(*f)))
		b = append(b, *f...)
	}
	return string(b)
}

// unpack decodes a string written by pack; the fields are substrings of s (no copies).
func unpack(s string) (a Attribution) {
	for _, f := range a.fields() {
		n, shift := 0, 0
		for {
			c := s[0]
			s = s[1:]
			n |= int(c&0x7f) << shift
			if c < 0x80 {
				break
			}
			shift += 7
		}
		*f, s = s[:n], s[n:]
	}
	return a
}

// MemoryMaxEntries caps the number of entries of the in-memory store; the byte budget (NewMemory) usually binds first.
// ponytail: fixed cap; beyond it visits of visitors idle for a while get split (see evict). Use Valkey if a single
// process must track more live visitors.
const MemoryMaxEntries = 2_000_000

// memEntryOverhead is the heap an entry costs besides its packed attribution: map slot (key, value, tophash and
// load-factor slack) plus the string allocation's size-class rounding (measured: see TestMemoryEntryBytes).
const memEntryOverhead = 112

func entryBytes(e memEntry) int { return len(e.attr) + memEntryOverhead }

// Memory is an in-process Store for single-worker deployments. An entry expires `timeout` after its
// visitor's latest event (event time); sweeps run every timeout/4, so the map holds the visitors of at most
// the last 1.25 × timeout, and a sweep that leaves less than half of the peak rebuilds the map (Go maps
// never shrink). At maxEntries entries or maxBytes estimated heap the visitors idle the longest are evicted early.
// ponytail: one global mutex; shard by key if a single worker ever contends on it.
type Memory struct {
	timeout    time.Duration
	maxEntries int
	maxBytes   int

	mu        sync.Mutex
	m         map[memKey]memEntry
	bytes     int // sum of entryBytes over m
	peak      int // largest len(m) since the map was last rebuilt
	lastSweep time.Time
}

// NewMemory returns an in-memory Store with the given inactivity timeout, MemoryMaxEntries and a budget of
// maxBytes estimated heap bytes (<= 0: entries cap only).
func NewMemory(timeout time.Duration, maxBytes int) *Memory {
	if maxBytes <= 0 {
		maxBytes = int(^uint(0) >> 1)
	}
	return &Memory{timeout: timeout, maxEntries: MemoryMaxEntries, maxBytes: maxBytes, m: map[memKey]memEntry{}}
}

// Session implements Store.
func (s *Memory) Session(_ context.Context, siteID uint32, visitorID uint64, at time.Time, first Attribution) (Session, error) {
	first = first.bounded()
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() { storeBytes.Set(float64(s.bytes)) }()
	if at.Sub(s.lastSweep) > s.timeout/4 {
		s.sweep(at, s.timeout)
		s.lastSweep = at
	}
	k := memKey{siteID, visitorID}
	ns, timeout := at.UnixNano(), int64(s.timeout)
	e, ok := s.m[k]
	if ok && e.last-ns > timeout {
		return straggler(first), nil
	}
	if !ok || ns-e.last > timeout || (ns >= e.last && first.newCampaign(unpack(e.attr))) {
		if ok {
			s.bytes -= entryBytes(e)
		}
		e = memEntry{id: newID(), attr: pack(first)}
		if !ok && (len(s.m) >= s.maxEntries || s.bytes+entryBytes(e) > s.maxBytes) {
			s.evict(at)
		}
		s.bytes += entryBytes(e)
	}
	e.last = max(e.last, ns)
	s.m[k] = e
	s.peak = max(s.peak, len(s.m))
	return Session{ID: e.id, Attribution: unpack(e.attr)}, nil
}

// sweep deletes the entries idle longer than idle at event time at.
func (s *Memory) sweep(at time.Time, idle time.Duration) {
	for k, e := range s.m {
		if at.UnixNano()-e.last > int64(idle) {
			delete(s.m, k)
			s.bytes -= entryBytes(e)
		}
	}
	if len(s.m) < s.peak/2 { // free the memory of a past peak (maps.Clone would keep the capacity)
		m := make(map[memKey]memEntry, len(s.m))
		maps.Copy(m, s.m)
		s.m, s.peak = m, len(m)
	}
}

// evict makes room in a full map: it drops entries idle longer than timeout/2, then /4, … until at most
// 90% of maxEntries and of maxBytes remain, so the visitors idle the longest go first (their next event starts
// a new visit).
func (s *Memory) evict(at time.Time) {
	n := len(s.m)
	for idle := s.timeout / 2; len(s.m) > s.maxEntries*9/10 || s.bytes > s.maxBytes/10*9; idle /= 2 {
		s.sweep(at, idle)
		if idle <= 0 {
			clear(s.m) // every entry is at least as recent as at: nothing better to evict by
			s.bytes = 0
		}
	}
	evictedTotal.Add(float64(n - len(s.m)))
}

// straggler is the session of an event that arrives (late or redelivered) more than the timeout before
// the visitor's live session: it belongs to an earlier visit that is no longer stored.
// ponytail: each straggler gets its own one-event session; keep a short history per visitor if late
// batches turn out to be common.
func straggler(first Attribution) Session { return Session{ID: newID(), Attribution: first} }

// Valkey is a Store shared by all workers. Expiry follows event time like Memory: the value stores the
// latest event time, the key TTL (timeout + valkeyTTLSlack, wall clock) only collects garbage.
// The value is the Session plus that time as compact JSON.
// ponytail: up to two round-trips per event; batch with DoMulti or a Lua script if worker throughput needs it.
type Valkey struct {
	c       valkey.Client
	timeout time.Duration
}

// NewValkey connects to Valkey/Redis (valkey:// or redis:// URL).
func NewValkey(url string, timeout time.Duration) (*Valkey, error) {
	if timeout < time.Second {
		return nil, errors.New("valkey session store: timeout must be >= 1s")
	}
	opt, err := valkey.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("parse valkey url: %w", err)
	}
	c, err := valkey.NewClient(opt)
	if err != nil {
		return nil, fmt.Errorf("connect valkey: %w", err)
	}
	return &Valkey{c: c, timeout: timeout}, nil
}

// Close closes the client.
func (v *Valkey) Close() { v.c.Close() }

// Ping checks connectivity (readiness).
func (v *Valkey) Ping(ctx context.Context) error {
	return v.c.Do(ctx, v.c.B().Ping().Build()).Error()
}

// valkeyTTLSlack keeps a session key alive past the timeout so events processed late (queue backlog,
// retries during an outage) still find it.
// ponytail: lags beyond an hour lose the session and start a new one; raise the slack if backlogs get longer.
const valkeyTTLSlack = time.Hour

// stored is the Valkey value: the session and its latest event time (Unix ms; 0 in values written before it existed).
type stored struct {
	Session
	Last int64 `json:"l,omitempty"`
}

func valkeyKey(siteID uint32, visitorID uint64) string {
	return "adnek:s:" + strconv.FormatUint(uint64(siteID), 10) + ":" + strconv.FormatUint(visitorID, 10)
}

// decode parses a stored value; ok is false for unreadable values (e.g. pre-attribution plain ids).
func decode(raw string) (s stored, ok bool) {
	return s, json.Unmarshal([]byte(raw), &s) == nil && s.ID != 0
}

// Session implements Store with the same event-time rules as Memory. A missing key is created with
// SET NX and a lost race reads the winner's session; a new visit (timeout, campaign change or an
// unreadable value) overwrites the key; a newer event of the live visit stores its time.
// ponytail: writes are last-writer-wins; two workers racing on the same visitor may write two sessions
// or move the stored time back. Use a Lua CAS script if that ever shows up in the data.
func (v *Valkey) Session(ctx context.Context, siteID uint32, visitorID uint64, at time.Time, first Attribution) (Session, error) {
	first = first.bounded()
	key := valkeyKey(siteID, visitorID)
	raw, err := v.c.Do(ctx, v.c.B().Get().Key(key).Build()).ToString()
	if err != nil && !valkey.IsValkeyNil(err) {
		return Session{}, fmt.Errorf("valkey get: %w", err)
	}
	ttl := v.timeout + valkeyTTLSlack
	put := func(s stored, nx bool) error {
		b, _ := json.Marshal(s) // plain struct of strings and ints: cannot fail
		cmd := v.c.B().Set().Key(key).Value(string(b))
		if nx {
			return v.c.Do(ctx, cmd.Nx().Ex(ttl).Build()).Error()
		}
		return v.c.Do(ctx, cmd.Ex(ttl).Build()).Error()
	}
	s := stored{Session: Session{ID: newID(), Attribution: first}, Last: at.UnixMilli()}
	if err == nil {
		cur, ok := decode(raw)
		if ok && cur.Last == 0 { // written before event times were stored: trust the TTL once
			cur.Last = s.Last
		}
		last := time.UnixMilli(cur.Last)
		switch {
		case ok && last.Sub(at) > v.timeout:
			return straggler(first), nil
		case ok && at.Sub(last) <= v.timeout && (at.Before(last) || !first.newCampaign(cur.Attribution)):
			if s.Last <= cur.Last {
				return cur.Session, nil
			}
			cur.Last = s.Last
			s = cur
		}
		if err := put(s, false); err != nil {
			return Session{}, fmt.Errorf("valkey set: %w", err)
		}
		return s.Session, nil
	}
	err = put(s, true)
	if err == nil {
		return s.Session, nil
	}
	if !valkey.IsValkeyNil(err) {
		return Session{}, fmt.Errorf("valkey set: %w", err)
	}
	raw, err = v.c.Do(ctx, v.c.B().Get().Key(key).Build()).ToString()
	if err != nil {
		return Session{}, fmt.Errorf("valkey get after lost race: %w", err)
	}
	cur, ok := decode(raw)
	if !ok {
		return Session{}, errors.New("valkey get after lost race: unreadable session value")
	}
	return cur.Session, nil
}
