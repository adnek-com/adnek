// Package audit writes security-relevant events to the audit log and keeps the monthly
// audit_events partitions ahead of time.
package audit

import (
	"context"
	"log/slog"
	"net/netip"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Actor types (audit_events.actor_type).
const (
	ActorUser           = "user"
	ActorServiceAccount = "service_account"
	ActorCLI            = "cli"
	ActorSystem         = "system"
	ActorAnonymous      = "anonymous"
)

// Outcomes (audit_events.outcome).
const (
	Success = "success"
	Denied  = "denied"
	Failure = "failure"
)

// Event is one audit_events row. IP is stored in full and truncated to /24 or /48 after IPTruncateAfter; UserAgent
// must already be reduced to browser + OS family (never a full user agent).
type Event struct {
	OrgID          uint32 // 0 = instance-level event
	ActorType      string
	ActorID        int64
	ActorLabel     string // email or name at the time
	CredentialType string
	CredentialID   int64
	OAuthClientID  string // OAuth credentials: the client (MCP app) that acted
	Action         string // e.g. auth.login, member.role_changed, token.created
	TargetType     string
	TargetID       string
	SiteID         uint32
	Outcome        string
	IP             netip.Addr
	UserAgent      string
	RequestID      string
	Details        map[string]any
}

// Store persists events (internal/storage/postgres).
type Store interface {
	InsertAuditEvent(ctx context.Context, e Event) error
}

// Filter selects one page of an org's audit log. OrgID, From and To are always set; zero values of
// the other fields do not filter. BeforeAt/BeforeID is the keyset cursor: the (occurred_at, id) of the last row of
// the previous page.
type Filter struct {
	OrgID uint32
	// AllOrgs reads the instance-wide log (instance admins only): every org plus instance-level rows,
	// narrowed to OrgID when that is set. Without it OrgID 0 returns nothing.
	AllOrgs      bool
	From, To     time.Time // [From, To)
	ActorType    string
	ActorID      int64
	Actor        string // case-insensitive substring of the actor's email or name
	TokenID      int64  // events made with this API token
	GrantID      int64  // events made through this OAuth grant
	ActionPrefix string // e.g. "member." or "token.created"
	TargetType   string
	TargetID     string
	SiteID       uint32
	Outcomes     []string // any of
	BeforeAt     time.Time
	BeforeID     int64
	Limit        int
}

// Record is a stored event as the audit viewer shows it.
type Record struct {
	Event      // Event.IP stays zero: see IP
	ID         int64
	OccurredAt time.Time
	IP         string // as stored: an address, or its /24 or /48 network after IPTruncateAfter
	ActorName  string // current name of the user or service account; empty once deleted
	OrgName    string // current name of Event.OrgID; empty for instance-level rows and deleted orgs
}

// Org names an organization in the instance-wide audit view's filter.
type Org struct {
	ID   uint32
	Name string
}

// ChainStatus is the result of checking audit hash chains (migration 00139): one per organization, chain 0 for
// instance-level events. Events written before the chains existed are not part of them.
type ChainStatus struct {
	Chains  int
	Events  int64  // chained events checked
	LastSeq int64  // the head's sequence number (one chain only)
	Head    []byte // the head's hash (one chain only): recorded elsewhere, it proves later that history was not rewritten
	Break   *ChainBreak
}

// ChainBreak is the first event at which a chain does not verify.
type ChainBreak struct {
	OrgID      uint32 // 0 = the instance-level chain
	Seq        int64
	EventID    int64 // 0 when the event is missing
	OccurredAt time.Time
	Reason     string // one of the Break* constants
}

// Break reasons.
const (
	BreakAltered   = "altered"   // the event's fields or hash were changed
	BreakUnlinked  = "unlinked"  // it does not point to the event before it
	BreakMissing   = "missing"   // events within retention are gone
	BreakTruncated = "truncated" // the newest events are gone
)

var writeFailures = promauto.NewCounter(prometheus.CounterOpts{
	Name: "adnek_audit_write_failures_total",
	Help: "Audit events that could not be stored (the audited action went ahead; see the error log).",
})

// Writer writes audit events synchronously: everything audited so far is a security event (§4.8).
// ponytail: no async batching; add the 1 s / 500 events batcher when high-volume events (MCP tool calls) arrive.
type Writer struct {
	Store Store
	Log   *slog.Logger
	// Changed, if set, is told of every stored successful event (internal/app: MCP resource subscriptions learn of
	// state changes from it). It must not block.
	Changed func(Event)
}

// Write stores e. A failure is counted (adnek_audit_write_failures_total) and logged, not returned: the audited
// action already happened, and an audit outage must not turn into a login outage. A nil Writer discards (tests, CLI
// without a database).
func (w *Writer) Write(ctx context.Context, e Event) {
	if w == nil || w.Store == nil {
		return
	}
	if e.Outcome == "" {
		e.Outcome = Success
	}
	// The event must be stored even when the request was cancelled right after the action.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := w.Store.InsertAuditEvent(ctx, e); err != nil {
		log := w.Log
		if log == nil {
			log = slog.Default()
		}
		writeFailures.Inc()
		log.ErrorContext(ctx, "audit write failed", "action", e.Action, "org_id", e.OrgID, "err", err)
	} else if w.Changed != nil && e.Outcome == Success {
		w.Changed(e)
	}
}
