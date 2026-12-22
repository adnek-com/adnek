// Package approval holds the MCP approvals and agent proposals (MCP concept §6.7 T2, §7 propose): what a client asked
// for, adnek's own diff of it, who may decide and how long it stays open. internal/api decides and runs them,
// internal/mcpserver files them; the rows live in Postgres (pending_approvals).
package approval

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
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
	// Stale: what a change would change was changed (or removed) since it was requested, so it no longer plans to the
	// diff on the approval page; nothing ran, and the requester may ask again.
	Stale = "stale"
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

// ErrUnavailable: a change could not be planned again because reading the current state failed (storage, query
// limit, timeout). The approval stays open; approving again later may work.
var ErrUnavailable = errors.New("the current state could not be read")

// ErrStale: a change no longer plans as it did when it was requested (its object changed or is gone).
var ErrStale = errors.New("changed since it was requested")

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
	// BeforeRefs and AfterRefs say, item by item, whom a list of recipients in Before and After names: "member:<user
	// id>" or "channel:<id>". The values name them as the requester may see them (masked without members:read); the
	// approval page names them again with the viewer's own rights (internal/api, resolved).
	BeforeRefs []string `json:"before_refs,omitempty" doc:"Recipients: member:<user id> or channel:<id> for each item of before."`
	AfterRefs  []string `json:"after_refs,omitempty" doc:"Recipients: member:<user id> or channel:<id> for each item of after."`
}

// Diff is adnek's own description of a change, built from its own data: what (object, label) and how (fields).
type Diff struct {
	Action string  `json:"action" enum:"create,update,delete,send"`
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
	// IngestToken (request_ingest_token) runs no request: approving creates the token as the approver, who needs a
	// fresh sign-in, and its secret is shown once in the approver's answer, never stored, logged or given to the client.
	IngestToken *IngestToken `json:"ingest_token,omitempty"`
	// SiteIDs are the sites of a change on several sites (scheduled reports): Perm is checked on each of them, as the
	// REST API does, instead of on the org.
	SiteIDs []uint32 `json:"site_ids,omitempty"`
	// Invite (invite_member) runs no request either: approving invites as the approver, who needs members:manage and a
	// fresh sign-in, and adnek emails the invitation only then. The client never sees the invitation link.
	Invite *Invite `json:"invite,omitempty"`
}

// TestSendTool is the write tool whose answer lists deliveries (NarrowResult).
const TestSendTool = "send_test_notification"

// NarrowResult is the API answer of an approved change as adnek stores it and shows it to the requester: a test send
// keeps of each delivery only kind, status and error (its target is a recipient's email address or a channel name).
func NarrowResult(tool string, v any) any {
	if tool != TestSendTool {
		return v
	}
	narrow := func(d any) any {
		m, _ := d.(map[string]any)
		out := map[string]any{}
		for _, k := range []string{"kind", "status", "error"} {
			if x, ok := m[k]; ok {
				out[k] = x
			}
		}
		return out
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	list, ok := m["deliveries"].([]any) // an alert's test; a webhook's or report's answers one delivery
	if !ok {
		return map[string]any{"deliveries": []any{narrow(m)}}
	}
	out := make([]any, len(list))
	for i, d := range list {
		out[i] = narrow(d)
	}
	return map[string]any{"deliveries": out}
}

// Invite is an invitation a client asked for (MCP concept §11 P4, the one IAM write over MCP): the org role, at most
// admin, and optional site roles.
type Invite struct {
	Email string        `json:"email"`
	Role  authz.OrgRole `json:"role"`
	Sites []InviteSite  `json:"sites,omitempty"`
}

// InviteSite is a site role of an Invite.
type InviteSite struct {
	SiteID uint32         `json:"site_id"`
	Role   authz.SiteRole `json:"role"`
}

// InviteRoleOK reports whether actor (an org role) may ask for or approve an invitation with role: only roles actor
// could assign itself and an admin could assign, so never owner or billing (MCP concept §11 P4: at most admin).
func InviteRoleOK(actor, role authz.OrgRole) bool {
	return authz.CanAssign(actor, role) && authz.CanAssign(authz.RoleAdmin, role)
}

// IngestToken is a server-side tracking token a client asked for: a service token with only ingest:write on SiteID.
type IngestToken struct {
	SiteID uint32 `json:"site_id"`
	Name   string `json:"name"`
}

// IngestTokenEnv is the environment variable the client's code reads the ingest token from (.env).
const IngestTokenEnv = "ADNEK_INGEST_TOKEN" //nolint:gosec // G101: the name of a variable, not a credential

// StepUp reports whether approving a needs a fresh sign-in: it deletes something, creates a secret or invites someone.
func (a Approval) StepUp() bool {
	for _, c := range a.Changes {
		if c.IngestToken != nil || c.Invite != nil {
			return true
		}
	}
	return a.Destructive
}

// SameDiff reports whether a and b describe the same change, compared as JSON (a stored diff comes back with its
// values decoded as plain JSON values).
func SameDiff(a, b Diff) bool { return canonical(a) == canonical(b) }

func canonical(v any) string {
	b, _ := json.Marshal(v)
	var plain any
	_ = json.Unmarshal(b, &plain)
	b, _ = json.Marshal(plain) // map keys sorted
	return string(b)
}

// Partly is the error text of change c whose request i (0-based) failed with msg: when earlier requests ran, it says
// so, as the REST API has no transactions across requests.
func (c Change) Partly(i int, msg string) string {
	if i == 0 {
		return msg
	}
	done := make([]string, i)
	for j, r := range c.Requests[:i] {
		done[j] = r.Method + " " + r.Path
	}
	return fmt.Sprintf("partly done: %s ran, then %s %s failed: %s", strings.Join(done, ", "), c.Requests[i].Method, c.Requests[i].Path, msg)
}

// Item is the outcome of one change of a plan or an approval, in order.
type Item struct {
	Tool   string `json:"tool"`
	Status string `json:"status" enum:"done,failed,not_run" doc:"done, failed (error says why) or not_run (an earlier change failed, so this one did not run)." jsonschema:"done, failed (error says why) or not_run (an earlier change failed, so this one did not run)."`
	Result any    `json:"result,omitempty" doc:"done: the API's answer, e.g. the created object." jsonschema:"done: the API's answer, e.g. the created object."`
	Error  string `json:"error,omitempty"`
}

// Item statuses.
const (
	ItemDone   = "done"
	ItemFailed = "failed"
	ItemNotRun = "not_run"
)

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
	m, ok := approver.Grants.Orgs[a.OrgID]
	return ok && authz.CanAssign(m.Role, authz.RoleOwner) // an owner: only owners hold everything an owner does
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
