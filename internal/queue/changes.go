package queue

import (
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"github.com/nats-io/nats.go"
)

// stateSubject is the core NATS subject of state changes, adnek.state.<org>.<site> (site 0: the organization). Core
// NATS, not JetStream: a replica that misses a change while it is down has no listener to tell.
const stateSubject = "adnek.state"

// StateChanges carries audited changes of an organization's or site's state (settings, configuration objects) from the
// replica that made them to every replica that serves MCP subscriptions (mcpserver, subscriptions/listen). Without a
// NATS connection it delivers within this process only.
type StateChanges struct {
	nc  *nats.Conn
	log *slog.Logger
	mu  sync.Mutex
	fns []func(orgID, siteID uint32, action string) // without NATS
}

// NewStateChanges carries changes over nc; nil: within this process.
func NewStateChanges(nc *nats.Conn, log *slog.Logger) *StateChanges {
	return &StateChanges{nc: nc, log: log}
}

// Publish announces a change of action on org (and site, or 0). Best effort: a lost change only delays a client's re-read.
func (c *StateChanges) Publish(orgID, siteID uint32, action string) {
	if c.nc == nil {
		c.mu.Lock()
		fns := append([]func(uint32, uint32, string){}, c.fns...)
		c.mu.Unlock()
		for _, fn := range fns {
			go fn(orgID, siteID, action)
		}
		return
	}
	subject := stateSubject + "." + strconv.FormatUint(uint64(orgID), 10) + "." + strconv.FormatUint(uint64(siteID), 10)
	if err := c.nc.Publish(subject, []byte(action)); err != nil {
		c.log.Warn("publish state change", "err", err)
	}
}

// Subscribe calls fn for every change of every replica (this one included) until stop.
func (c *StateChanges) Subscribe(fn func(orgID, siteID uint32, action string)) (stop func(), err error) {
	if c.nc == nil {
		c.mu.Lock()
		c.fns = append(c.fns, fn)
		c.mu.Unlock()
		return func() {}, nil // ponytail: never removed; the MCP handlers subscribe once per process
	}
	sub, err := c.nc.Subscribe(stateSubject+".>", func(m *nats.Msg) {
		parts := strings.Split(m.Subject, ".")
		if len(parts) != 4 {
			return
		}
		org, err1 := strconv.ParseUint(parts[2], 10, 32)
		site, err2 := strconv.ParseUint(parts[3], 10, 32)
		if err1 != nil || err2 != nil {
			return
		}
		fn(uint32(org), uint32(site), string(m.Data))
	})
	if err != nil {
		return nil, err
	}
	return func() { _ = sub.Unsubscribe() }, nil
}
