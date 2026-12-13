package session

import (
	"context"
	"fmt"
	"time"

	"github.com/valkey-io/valkey-go"
)

// AliasProp is the reserved prop in which the collector passes, with a consented event, the visitor's cookieless id of
// the same request (hex). The NUL byte keeps it apart from every prop a client can send (keys are [A-Za-z0-9_.-]).
// The ingest worker removes it before enrichment and calls Store.Adopt with it; it is never stored.
const AliasProp = "\x00alias"

// Adopt implements Store: when visitor to has no live visit at time at and visitor from has one, to gets a copy of it
// (same session id and attribution). A visitor who consents in the middle of a cookieless visit keeps that visit and
// its campaign instead of starting a new direct one (docs/privacy-and-compliance.md).
func (s *Memory) Adopt(_ context.Context, siteID uint32, from, to uint64, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ns, timeout := at.UnixNano(), int64(s.timeout)
	live := func(e memEntry, ok bool) bool { return ok && ns-e.last <= timeout && e.last-ns <= timeout }
	k := memKey{siteID, to}
	old, ok := s.m[k]
	if live(old, ok) {
		return nil
	}
	e, found := s.m[memKey{siteID, from}]
	if !live(e, found) {
		return nil
	}
	if ok {
		s.bytes -= entryBytes(old)
	} else if len(s.m) >= s.maxEntries || s.bytes+entryBytes(e) > s.maxBytes {
		s.evict(at)
	}
	s.m[k] = e
	s.bytes += entryBytes(e)
	s.peak = max(s.peak, len(s.m))
	storeBytes.Set(float64(s.bytes))
	return nil
}

// Adopt implements Store like Memory.Adopt.
// ponytail: one extra GET per consented event; fold it into Session's GET (Lua script) if worker throughput needs it.
// A key of to that has expired but is not yet collected (TTL slack) blocks the copy (SET NX); its next event then
// starts a new visit, as without Adopt.
func (v *Valkey) Adopt(ctx context.Context, siteID uint32, from, to uint64, at time.Time) error {
	raw, err := v.c.Do(ctx, v.c.B().Get().Key(valkeyKey(siteID, from)).Build()).ToString()
	if valkey.IsValkeyNil(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("valkey get: %w", err)
	}
	cur, ok := decode(raw)
	if !ok || cur.Last == 0 {
		return nil
	}
	if last := time.UnixMilli(cur.Last); at.Sub(last) > v.timeout || last.Sub(at) > v.timeout {
		return nil
	}
	err = v.c.Do(ctx, v.c.B().Set().Key(valkeyKey(siteID, to)).Value(raw).Nx().Ex(v.timeout+valkeyTTLSlack).Build()).Error()
	if err != nil && !valkey.IsValkeyNil(err) {
		return fmt.Errorf("valkey set: %w", err)
	}
	return nil
}

// Live implements Store: the visit of visitor that is live at time at (within the timeout of its latest event, on
// either side), unchanged.
func (s *Memory) Live(_ context.Context, siteID uint32, visitorID uint64, at time.Time) (Session, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[memKey{siteID, visitorID}]
	if ns, timeout := at.UnixNano(), int64(s.timeout); !ok || ns-e.last > timeout || e.last-ns > timeout {
		return Session{}, false, nil
	}
	return Session{ID: e.id, Attribution: unpack(e.attr)}, true, nil
}

// Live implements Store like Memory.Live (one GET). A value written before event times were stored counts as live
// while its key exists, as in Session.
func (v *Valkey) Live(ctx context.Context, siteID uint32, visitorID uint64, at time.Time) (Session, bool, error) {
	raw, err := v.c.Do(ctx, v.c.B().Get().Key(valkeyKey(siteID, visitorID)).Build()).ToString()
	if valkey.IsValkeyNil(err) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, fmt.Errorf("valkey get: %w", err)
	}
	cur, ok := decode(raw)
	if !ok {
		return Session{}, false, nil
	}
	if last := time.UnixMilli(cur.Last); cur.Last != 0 && (at.Sub(last) > v.timeout || last.Sub(at) > v.timeout) {
		return Session{}, false, nil
	}
	return cur.Session, true, nil
}
