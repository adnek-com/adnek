// Package approval holds the MCP approvals and agent proposals (MCP concept §6.7 T2, §7 propose): what a client asked
// for, adnek's own diff of it, who may decide and how long it stays open. internal/api decides and runs them,
// internal/mcpserver files them; the rows live in Postgres (pending_approvals).
package approval

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
)

// Kinds.
const (
	KindChange   = "change"   // one T2 tool call (or a T1 call under write_mode propose)
	KindProposal = "proposal" // an agent's proposal: text, optionally changes
)

// Statuses.
const (
	Open     = "open"
	Approved = "approved"
	Denied   = "denied"
	Expired  = "expired"
	Failed   = "failed" // approved, but a change failed when it ran
)

// Lifetimes (concept §6.7): 10 minutes while a person sits in the chat (OAuth, personal tokens), 24 hours for service
// accounts and agents; a proposal waits a week for its supervisor.
const (
	InteractiveTTL = 10 * time.Minute
	AgentTTL       = 24 * time.Hour
	ProposalTTL    = 7 * 24 * time.Hour
)

// MaxOpen is how many approvals and proposals one credential may have open at a time (concept §6.7, risk 4).
const MaxOpen = 10

// MaxChanges bounds the changes of one proposal.
const MaxChanges = 20

// ErrTooMany: the credential already has MaxOpen open approvals.
var ErrTooMany = errors.New("this connection already has 10 open approvals or proposals; wait until they are decided or expire")

// ErrNotFound: no such approval, or not one the caller may see.
var ErrNotFound = errors.New("approval not found")

// ErrDecided: the approval is no longer open.
var ErrDecided = errors.New("this approval is no longer open")

// Request is one /api/v1 call a change runs as (internal/api Dispatch).
type Request struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body,omitempty"`
}

// Field is one line of a diff: nil Before for a new value, nil After for a removed one.
type Field struct {
	Field  string `json:"field"`
	Before any    `json:"before,omitempty"`
	After  any    `json:"after,omitempty"`
}

// Diff is adnek's own description of a change, built from its own data: what (object, label) and how (fields).
type Diff struct {
	Action string  `json:"action" enum:"create,update,delete"`
	Object string  `json:"object" doc:"What changes: annotation, segment, goal, site."`
	Label  string  `json:"label" doc:"The object's name in adnek, e.g. the goal or site name."`
	SiteID uint32  `json:"site_id,omitempty"`
	Fields []Field `json:"fields" nullable:"false"`
}

// Change is one tool call of an approval: the tool and its arguments as the client sent them, the permission it needs
// (Perm, on SiteID or the org), the diff and the requests it runs as.
type Change struct {
	Tool        string           `json:"tool"`
	Args        json.RawMessage  `json:"args"`
	Perm        authz.Permission `json:"perm"`
	Destructive bool             `json:"destructive"`
	Diff        Diff             `json:"diff"`
	Requests    []Request        `json:"requests"`
}

// Evidence is a reference an agent gives for a proposal: a tool call or query it ran, with a note. Untrusted text.
type Evidence struct {
	Tool string         `json:"tool,omitempty" maxLength:"64"`
	Args map[string]any `json:"args,omitempty"`
	Note string         `json:"note,omitempty" maxLength:"500"`
}

// Approval is one row of pending_approvals.
type Approval struct {
	ID               string
	OrgID            uint32
	Kind             string
	Status           string
	CredType         authz.CredType
	CredID           int64
	UserID           int64 // the requesting user (OAuth grant, personal token); 0 for service accounts
	ServiceAccountID int64
	ClientID         string
	Title            string
	Rationale        string // untrusted
	Evidence         []Evidence
	Changes          []Change
	Destructive      bool
	Result           json.RawMessage
	Error            string
	DecidedBy        int64
	CreatedAt        time.Time
	ExpiresAt        time.Time
	DecidedAt        *time.Time
}

// TTL is how long a new approval of kind for p stays open.
func TTL(kind string, p authz.Principal) time.Duration {
	switch {
	case kind == KindProposal:
		return ProposalTTL
	case p.Kind == authz.KindServiceAccount:
		return AgentTTL
	}
	return InteractiveTTL
}

// Account is what the decider rule needs to know about a service account.
type Account struct {
	Kind             string // agent, integration, ...
	SupervisorUserID int64
}

// MayDecide reports whether the signed-in user approver may decide a: the requesting user for OAuth grants and personal
// tokens (the person in the chat), else the service account's supervisor or an owner of the org. Holding the
// permissions is checked separately (the changes run with the rights of both).
func MayDecide(a Approval, approver authz.Principal, sa Account) bool {
	if approver.Kind != authz.KindUser || approver.Cred.Type != authz.CredSession {
		return false
	}
	if a.UserID != 0 {
		return approver.UserID == a.UserID
	}
	if sa.SupervisorUserID != 0 && approver.UserID == sa.SupervisorUserID {
		return true
	}
	return approver.Grants.Orgs[a.OrgID].Role == authz.RoleOwner
}

// WriteRef is a write tool call by reference (mcp_writes): its client_ref (idempotency key per credential) or a used
// T1 confirmation (Ref confirm:<nonce>). Result is nil while the call runs.
type WriteRef struct {
	OrgID    uint32
	CredType string
	CredID   int64
	Ref      string
	Tool     string
	ArgsHash string
	Result   json.RawMessage
}
