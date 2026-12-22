package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// MCP approvals and agent proposals (MCP concept §6.7 T2, §7 propose, §6.8): the inbox of the person who decides
// (GET /me/approvals), the open approvals of an organization (Settings › AI access), one approval for /approve/<id>,
// and approve or deny. Only a browser session decides, and only the person the approval waits for: the requesting
// user for OAuth grants and personal tokens, the supervisor or an owner for service accounts (approval.MayDecide).
// Approving runs the changes at once, through Dispatch, as the approver with the requester's current rights on top
// (authz.Principal.Agent: both must allow every check); deletions need a fresh sign-in.

// ApprovalStore keeps approvals (internal/storage/postgres). Errors: approval.ErrNotFound, approval.ErrTooMany,
// approval.ErrDecided.
type ApprovalStore interface {
	// CreateApproval stores a new open approval unless its credential already has maxOpen open ones.
	CreateApproval(ctx context.Context, a approval.Approval, maxOpen int) (approval.Approval, error)
	Approval(ctx context.Context, orgID uint32, id string) (approval.Approval, error)
	// ListApprovals lists an org's approvals, newest first: open ones only with open, else all (at most limit).
	ListApprovals(ctx context.Context, orgID uint32, open bool, limit int) ([]approval.Approval, error)
	// DecideApproval moves an open approval to status (approved or denied) by user decidedBy.
	DecideApproval(ctx context.Context, orgID uint32, id, status string, decidedBy int64) (approval.Approval, error)
	// FinishApproval records the outcome of an approved one: status approved or failed, the results or the error.
	FinishApproval(ctx context.Context, orgID uint32, id, status string, result json.RawMessage, errText string) error
	// ExpireApprovals marks the org's open approvals past their expiry expired and returns them.
	ExpireApprovals(ctx context.Context, orgID uint32) ([]approval.Approval, error)
}

// RequesterLoader loads the current principal of the credential an approval came from (iam tokens, OAuth grants);
// iam.ErrUnauthenticated when it is revoked, expired or its owner is gone.
type RequesterLoader interface {
	Requester(ctx context.Context, orgID uint32, cred authz.CredType, id int64) (authz.Principal, error)
}

// ApprovalRequester describes who asked.
type ApprovalRequester struct {
	CredentialType   string `json:"credential_type" doc:"oauth, personal_token or service_token"`
	CredentialID     int64  `json:"credential_id"`
	UserID           int64  `json:"user_id,omitempty" doc:"OAuth grants and personal tokens: the person in the chat"`
	ServiceAccountID int64  `json:"service_account_id,omitempty"`
	Name             string `json:"name" doc:"The service account's name, or the OAuth client id; empty for personal tokens"`
	Kind             string `json:"kind,omitempty" doc:"Service accounts: agent, integration, ci or legacy"`
	Group            string `json:"group,omitempty" doc:"Agents: their group label"`
}

// ApprovalChange is one change of an approval as the UI shows it: adnek's own diff.
type ApprovalChange struct {
	Tool        string        `json:"tool"`
	Perm        string        `json:"permission"`
	Destructive bool          `json:"destructive"`
	Diff        approval.Diff `json:"diff"`
}

// Approval is an approval or proposal as the API returns it.
type Approval struct {
	ID          string              `json:"id"`
	OrgID       uint32              `json:"org_id"`
	Kind        string              `json:"kind" enum:"change,proposal"`
	Status      string              `json:"status" enum:"open,approved,denied,expired,failed,stale" doc:"stale: what a change would change was changed since it was requested; nothing ran."`
	Requester   ApprovalRequester   `json:"requester"`
	Title       string              `json:"title" doc:"Untrusted for proposals: written by the agent."`
	Rationale   string              `json:"rationale" doc:"Untrusted text written by the agent or client; shown as plain text."`
	Evidence    []approval.Evidence `json:"evidence" nullable:"false" doc:"Untrusted references the agent gave (tool calls, notes)."`
	Changes     []ApprovalChange    `json:"changes" nullable:"false"`
	Destructive bool                `json:"destructive" doc:"A change deletes something: approving needs a fresh sign-in."`
	Result      json.RawMessage     `json:"result,omitempty" doc:"After approval: the outcome of each change, in order: {tool, status (done, failed or not_run), result (the API response; of a test send only each delivery's kind, status and error), error}."`
	Error       string              `json:"error,omitempty"`
	CreatedAt   time.Time           `json:"created_at"`
	ExpiresAt   time.Time           `json:"expires_at"`
	DecidedAt   *time.Time          `json:"decided_at,omitempty"`
	DecidedBy   int64               `json:"decided_by,omitempty"`
	CanDecide   bool                `json:"can_decide" doc:"You are the person this approval waits for."`
	StepUp      bool                `json:"step_up" doc:"Approving needs a recent sign-in: a change deletes something or creates a secret."`
	// Resolved names the recipients of the diffs with the viewer's own rights, for the approval page only (getApproval,
	// approve, deny); the diffs keep the requester's labels and no list or token sees it.
	Resolved map[string]string `json:"resolved,omitempty" doc:"Only on one approval (getApproval, approve, deny): the recipients the diffs refer to (a field's before_refs and after_refs), named with your own rights at read time. member:<user id> as name and email only when you may read the members (members:read), channel:<id> as name, kind and host when you may read the organization. Missing: show the diff's own value."`
	// IngestToken carries the secret of a request_ingest_token change, in the answer of approveApproval only.
	IngestToken *IngestTokenSecret `json:"ingest_token,omitempty" doc:"Only in the answer of approveApproval, once: the ingest token that was created. adnek stores no copy, and the requesting client never sees it."`
}

// IngestTokenSecret is a new ingest token as its approver sees it, once.
type IngestTokenSecret struct {
	ID               int64      `json:"id"`
	ServiceAccountID int64      `json:"service_account_id"`
	Name             string     `json:"name"`
	SiteID           uint32     `json:"site_id"`
	EnvVar           string     `json:"env_var" doc:"The environment variable the requesting client's code reads it from, e.g. in .env."`
	Token            string     `json:"token" doc:"The secret (adks_…); shown only now."`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
}

// ApprovalsOutput lists approvals.
type ApprovalsOutput struct {
	Body struct {
		Approvals []Approval `json:"approvals" nullable:"false"`
	}
}

// ApprovalOutput is one approval.
type ApprovalOutput struct {
	Body Approval
}

// ApprovalInput addresses one approval.
type ApprovalInput struct {
	ID string `path:"id" maxLength:"64" doc:"Approval id"`
}

// OrgApprovalsInput lists an org's approvals.
type OrgApprovalsInput struct {
	OrgID uint32 `path:"org_id"`
	All   bool   `query:"all" doc:"Also the decided and expired ones of the last weeks (at most 100); default: open ones."`
}

// WriteWithoutConfirmationInput sets a service account's write_without_confirmation.
type WriteWithoutConfirmationInput struct {
	OrgID uint32 `path:"org_id"`
	ID    int64  `path:"id"`
	Body  struct {
		Enabled bool `json:"enabled" doc:"true: the account's MCP changes skip the confirmation step (T1); false: they need it again. Approvals (T2) stay."`
	}
}

// WriteWithoutConfirmationOutput echoes the setting.
type WriteWithoutConfirmationOutput struct {
	Body struct {
		Enabled bool `json:"enabled"`
	}
}

const approvalsDescription = "MCP changes that need a human (MCP concept: tier T2, and T1 under write_mode propose) and " +
	"agents' proposals wait here until the person they wait for approves or denies them: the user of an OAuth grant or " +
	"personal token, the supervisor or an owner for a service account. Approving runs the changes at once with the " +
	"rights of both the approver and the requester, after planning each again: one that would now change something else " +
	"(changed since it was requested) is marked stale and nothing runs. Deletions, secrets (ingest tokens) and invitations need a recent sign-in; an approved invitation is emailed by adnek in the approver's name; " +
	"an ingest token's secret is in the answer of approveApproval only, once. Open approvals expire (10 minutes " +
	"for people in a chat, 24 hours for service accounts, 7 days for proposals)."

func registerApprovals(api huma.API, h *handlers) {
	o := h.o
	need := func() error {
		if o.Approvals == nil || o.IAM == nil {
			return huma.Error503ServiceUnavailable("approvals are not available")
		}
		return nil
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "listMyApprovals", Method: http.MethodGet, Path: "/api/v1/me/approvals",
		Summary: "Approvals waiting for me", Description: "Open approvals and proposals in every organization that wait for " +
			"your decision. " + approvalsDescription, Tags: []string{"approvals"},
	}, permAccount, true), func(ctx context.Context, _ *struct{}) (*ApprovalsOutput, error) {
		p, _, err := account(ctx, authz.SessionOnly)
		if err == nil {
			err = need()
		}
		if err != nil {
			return nil, err
		}
		out := &ApprovalsOutput{}
		out.Body.Approvals = []Approval{}
		for _, org := range readableOrgs(p) {
			list, err := h.listApprovals(authz.WithTenant(ctx, org), org, true)
			if err != nil {
				return nil, err
			}
			for _, a := range list {
				if v := h.approvalView(ctx, p, a); v.CanDecide {
					out.Body.Approvals = append(out.Body.Approvals, v)
				}
			}
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "listOrgApprovals", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/approvals",
		Summary: "Approvals and proposals of an organization", Description: approvalsDescription, Tags: []string{"approvals"},
	}, string(authz.TokensManage), true), func(ctx context.Context, in *OrgApprovalsInput) (*ApprovalsOutput, error) {
		p, err := h.require(ctx, authz.TokensManage, authz.Org(in.OrgID), authz.SessionOnly)
		if err == nil {
			err = need()
		}
		if err != nil {
			return nil, err
		}
		list, err := h.listApprovals(ctx, in.OrgID, !in.All)
		if err != nil {
			return nil, err
		}
		out := &ApprovalsOutput{}
		out.Body.Approvals = make([]Approval, len(list))
		for i, a := range list {
			out.Body.Approvals[i] = h.approvalView(ctx, p, a)
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getApproval", Method: http.MethodGet, Path: "/api/v1/approvals/{id}",
		Summary: "One approval or proposal", Description: "For the approval page (/approve/<id>): visible to the person it " +
			"waits for and to owners and admins (tokens:manage). " + approvalsDescription, Tags: []string{"approvals"},
	}, permAccount, true), func(ctx context.Context, in *ApprovalInput) (*ApprovalOutput, error) {
		p, a, err := h.findApproval(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return &ApprovalOutput{Body: h.approvalPage(ctx, p, a)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "approveApproval", Method: http.MethodPost, Path: "/api/v1/approvals/{id}/approve",
		Summary: "Approve and run", Description: "Runs the changes now and returns the approval with the outcome of each (status " +
			"approved) or the first error (status failed). 401 reauth_required for deletions and ingest tokens without a recent sign-in; 409 stale when a " +
			"change no longer plans as requested (the approval is closed), agent_unsupervised or requester_gone; 503 when the current " +
			"state could not be read (the approval stays open). " +
			approvalsDescription, Tags: []string{"approvals"},
	}, permAccount, true), func(ctx context.Context, in *ApprovalInput) (*ApprovalOutput, error) {
		p, a, err := h.findApproval(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		a, secret, err := h.approve(ctx, p, a)
		if err != nil {
			return nil, err
		}
		out := &ApprovalOutput{Body: h.approvalPage(ctx, p, a)}
		out.Body.IngestToken = secret
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "denyApproval", Method: http.MethodPost, Path: "/api/v1/approvals/{id}/deny",
		Summary: "Deny (or dismiss a proposal)", Description: approvalsDescription, Tags: []string{"approvals"},
	}, permAccount, true), func(ctx context.Context, in *ApprovalInput) (*ApprovalOutput, error) {
		p, a, err := h.findApproval(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if !h.mayDecide(ctx, p, a) {
			return nil, problem(http.StatusForbidden, authz.ReasonRole, "this approval waits for someone else")
		}
		if a, err = o.Approvals.DecideApproval(ctx, a.OrgID, a.ID, approval.Denied, p.UserID); err != nil {
			return nil, approvalError(ctx, err)
		}
		h.auditApproval(ctx, a, "approval.denied", nil)
		return &ApprovalOutput{Body: h.approvalPage(ctx, p, a)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "setWriteWithoutConfirmation", Method: http.MethodPut,
		Path:    "/api/v1/orgs/{org_id}/service-accounts/{id}/write-without-confirmation",
		Summary: "Let a service account skip MCP confirmations", Description: "Its MCP changes that need a confirmation (T1) " +
			"then run directly; changes that need an approval (T2) still do, and write_mode propose still turns " +
			"confirmations into approvals. Owners only, with a recent sign-in; audited.", Tags: []string{"service-accounts"},
	}, string(authz.SecurityManage), true), func(ctx context.Context, in *WriteWithoutConfirmationInput) (*WriteWithoutConfirmationOutput, error) {
		// security:manage is owner-only and sensitive (session, fresh sign-in).
		if _, err := h.require(ctx, authz.SecurityManage, authz.Org(in.OrgID)); err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		if err := o.IAM.SetWriteWithoutConfirmation(ctx, in.OrgID, in.ID, in.Body.Enabled); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "service_account.write_without_confirmation", TargetType: "service_account",
			TargetID: itoa(in.ID), Details: map[string]any{"enabled": in.Body.Enabled}})
		out := &WriteWithoutConfirmationOutput{}
		out.Body.Enabled = in.Body.Enabled
		return out, nil
	})
}

// listApprovals expires the org's overdue approvals (audited) and lists them.
func (h *handlers) listApprovals(ctx context.Context, orgID uint32, open bool) ([]approval.Approval, error) {
	h.expireApprovals(ctx, orgID)
	list, err := h.o.Approvals.ListApprovals(ctx, orgID, open, 100)
	if err != nil {
		return nil, approvalError(ctx, err)
	}
	return list, nil
}

// expireApprovals marks overdue approvals of org expired: the status changes when it is next looked at (no job).
func (h *handlers) expireApprovals(ctx context.Context, orgID uint32) {
	gone, err := h.o.Approvals.ExpireApprovals(ctx, orgID)
	if err != nil {
		slog.WarnContext(ctx, "expire approvals", "err", err)
	}
	for _, a := range gone {
		ExpiredAudit(ctx, h.o.Audit, a)
	}
}

// ExpiredAudit writes the approval.expired entry of a (system actor), for every path that notices it.
func ExpiredAudit(ctx context.Context, w *audit.Writer, a approval.Approval) {
	if w != nil {
		w.Write(ctx, audit.Event{OrgID: a.OrgID, ActorType: audit.ActorSystem, Action: "approval.expired", TargetType: "approval",
			TargetID: a.ID, Details: map[string]any{"kind": a.Kind, "tools": tools(a), "credential_type": a.CredType,
				"credential_id": a.CredID}})
	}
}

func tools(a approval.Approval) []string {
	out := make([]string, len(a.Changes))
	for i, c := range a.Changes {
		out[i] = c.Tool
	}
	return out
}

// findApproval finds approval id in the caller's orgs (a browser session) and checks that the caller may see it: the
// person it waits for, or tokens:manage in its org. Anything else is the same 404.
func (h *handlers) findApproval(ctx context.Context, id string) (authz.Principal, approval.Approval, error) {
	p, _, err := account(ctx, authz.SessionOnly)
	if err == nil && (h.o.Approvals == nil || h.o.IAM == nil) {
		err = huma.Error503ServiceUnavailable("approvals are not available")
	}
	if err != nil {
		return p, approval.Approval{}, err
	}
	for _, org := range readableOrgs(p) {
		octx := authz.WithTenant(ctx, org)
		a, err := h.o.Approvals.Approval(octx, org, id)
		if errors.Is(err, approval.ErrNotFound) {
			continue
		}
		if err != nil {
			return p, a, approvalError(ctx, err)
		}
		if a.Status == approval.Open && time.Now().After(a.ExpiresAt) {
			h.expireApprovals(octx, org)
			a.Status = approval.Expired
		}
		if !h.mayDecide(ctx, p, a) && !authz.Decide(p, authz.TokensManage, authz.Org(org)).Allowed() {
			break
		}
		authz.Scope(ctx, org) // the request now reads and writes this org (row-level security)
		return p, a, nil
	}
	return p, approval.Approval{}, errNotFound("approval")
}

// mayDecide reports whether p is the person a waits for (approval.MayDecide).
func (h *handlers) mayDecide(ctx context.Context, p authz.Principal, a approval.Approval) bool {
	var acc approval.Account
	if a.ServiceAccountID != 0 {
		sa, err := h.o.IAM.ServiceAccount(authz.WithTenant(ctx, a.OrgID), a.OrgID, a.ServiceAccountID)
		if err != nil {
			return false
		}
		acc = approval.Account{Kind: sa.Kind, SupervisorUserID: sa.SupervisorUserID}
	}
	return approval.MayDecide(a, p, acc)
}

// approve runs an open approval for approver p: the requester's current rights and p's together (authz Agent). The
// secret of an ingest token it created comes back separately, for this answer only.
func (h *handlers) approve(ctx context.Context, p authz.Principal, a approval.Approval) (approval.Approval, *IngestTokenSecret, error) {
	var secret *IngestTokenSecret
	a, err := h.approveRun(ctx, p, a, &secret)
	return a, secret, err
}

func (h *handlers) approveRun(ctx context.Context, p authz.Principal, a approval.Approval, secret **IngestTokenSecret) (approval.Approval, error) {
	if a.Status != approval.Open {
		return a, approvalError(ctx, approval.ErrDecided)
	}
	if !h.mayDecide(ctx, p, a) {
		return a, problem(http.StatusForbidden, authz.ReasonRole, "this approval waits for someone else")
	}
	if a.StepUp() && time.Since(p.AuthTime) > authz.StepUpMaxAge { // deletions and secrets: a fresh sign-in (concept §6.7)
		return a, decisionError(authz.Decision{Outcome: authz.ReauthRequired, Reason: authz.ReasonReauth, Method: "any"})
	}
	if h.o.Requesters == nil || len(a.Changes) > 0 && h.o.Replan == nil {
		return a, huma.Error503ServiceUnavailable("approvals are not available")
	}
	req, err := h.o.Requesters.Requester(ctx, a.OrgID, a.CredType, a.CredID)
	switch {
	case errors.Is(err, iam.ErrAgentUnsupervised):
		return a, problem(http.StatusConflict, "agent_unsupervised", "the agent that asked for this is suspended because it has no "+
			"supervisor: assign one under Settings › AI access to approve it, or deny it")
	case errors.Is(err, iam.ErrUnauthenticated):
		return a, problem(http.StatusConflict, "requester_gone", "the connection that asked for this was revoked or expired; deny it")
	case err != nil:
		slog.ErrorContext(ctx, "load approval requester", "err", err)
		return a, huma.Error500InternalServerError("could not load the requester")
	}
	req.Via = authz.ViaMCP
	run := p
	run.Agent = &req
	for _, c := range a.Changes { // both must hold every permission before anything runs
		rs := []authz.Resource{authz.Org(a.OrgID)}
		switch {
		case c.Diff.SiteID != 0:
			rs = []authz.Resource{authz.Site(a.OrgID, c.Diff.SiteID, true)}
		case len(c.SiteIDs) > 0: // scheduled reports: on every site, as the REST API checks them
			rs = rs[:0]
			for _, id := range c.SiteIDs {
				rs = append(rs, authz.Site(a.OrgID, id, true))
			}
		}
		for _, r := range rs {
			if d := authz.Decide(run, c.Perm, r); !d.Allowed() && d.Outcome != authz.NotFound {
				who := "you"
				if authz.Decide(p, c.Perm, r).Allowed() {
					who = "the requester"
				}
				return a, problem(http.StatusForbidden, d.Reason, who+" may not "+c.Tool+" ("+string(c.Perm)+"); deny it")
			}
		}
		// An ingest token is created by the approver alone (the service-token flow: session, fresh sign-in); the
		// requester never holds ingest:write or service_accounts:manage.
		if d := authz.Decide(p, authz.ServiceAccountsManage, authz.Org(a.OrgID), authz.Sensitive); c.IngestToken != nil && !d.Allowed() {
			return a, decisionError(d)
		}
		// An invitation likewise (invite_member, the one IAM write over MCP): the approver invites, so they need
		// members:manage with a session and a fresh sign-in, and the role stays within theirs and at most admin.
		if c.Invite != nil {
			if d := authz.Decide(p, authz.MembersManage, authz.Org(a.OrgID), authz.Sensitive); !d.Allowed() {
				return a, decisionError(d)
			}
			if !approval.InviteRoleOK(p.Grants.Orgs[a.OrgID].Role, c.Invite.Role) {
				return a, problem(http.StatusForbidden, authz.ReasonRole, "you may not invite someone as "+string(c.Invite.Role)+"; deny it")
			}
		}
	}
	// Every change is planned again, now, as both: it runs only if it still changes exactly what the approver sees.
	// A change made in between (an excluded parameter, a goal edited in the UI) would otherwise be overwritten by the
	// complete list or object the change was planned with.
	changes := make([]approval.Change, len(a.Changes))
	for i, c := range a.Changes {
		fresh, err := h.o.Replan(ctx, run, c)
		switch {
		case errors.Is(err, approval.ErrUnavailable): // nothing decided: the approval stays open for another try
			slog.WarnContext(ctx, "replan approval", "approval", a.ID, "err", err)
			return a, huma.Error503ServiceUnavailable("the current state could not be read, so nothing ran; approve again in a moment")
		case errors.Is(err, approval.ErrStale):
			return h.stale(ctx, a, p, c.Tool+": "+strings.TrimPrefix(err.Error(), approval.ErrStale.Error()+": "))
		case err != nil: // the requester's restrictions rule it out now
			return a, problem(http.StatusForbidden, authz.ReasonPolicy, err.Error()+"; deny it")
		case !approval.SameDiff(fresh.Diff, c.Diff):
			return h.stale(ctx, a, p, c.Tool+": what it would change was changed")
		}
		changes[i] = fresh
	}
	if a, err = h.o.Approvals.DecideApproval(ctx, a.OrgID, a.ID, approval.Approved, p.UserID); err != nil {
		return a, approvalError(ctx, err)
	}
	ctx = context.WithoutCancel(ctx) // decided: the changes run to the end even if the browser goes away
	items, failure := h.runChanges(ctx, run, a.OrgID, changes, secret)
	a.Status, a.Error = approval.Approved, failure
	if failure != "" {
		a.Status = approval.Failed
	}
	a.Result, _ = json.Marshal(items)
	if err := h.o.Approvals.FinishApproval(ctx, a.OrgID, a.ID, a.Status, a.Result, truncate(failure, 1000)); err != nil {
		slog.ErrorContext(ctx, "finish approval", "err", err)
	}
	h.auditApproval(ctx, a, "approval.granted", map[string]any{"outcome": a.Status, "error": failure})
	return a, nil
}

// runChanges runs approved changes in order as run and stops at the first failure: one item per change (done,
// failed or not_run, as apply_config_plan reports them) and the failure's text. A change of several requests that
// fails part-way says which ran (approval.Change.Partly).
func (h *handlers) runChanges(ctx context.Context, run authz.Principal, orgID uint32, changes []approval.Change, secret **IngestTokenSecret) ([]approval.Item, string) {
	items := make([]approval.Item, len(changes))
	failure := ""
	for i, c := range changes {
		items[i] = approval.Item{Tool: c.Tool, Status: approval.ItemNotRun}
		if failure != "" {
			continue
		}
		if c.IngestToken != nil || c.Invite != nil {
			var res any
			var err error
			if c.IngestToken != nil {
				res, err = h.createIngestToken(ctx, run, orgID, *c.IngestToken, secret)
			} else {
				res, err = h.approvedInvite(ctx, run, orgID, *c.Invite)
			}
			items[i].Status, items[i].Result = approval.ItemDone, res
			if err != nil {
				items[i].Status, items[i].Result, items[i].Error = approval.ItemFailed, nil, err.Error()
				failure = c.Tool + ": " + err.Error()
			}
			continue
		}
		var last json.RawMessage
		for j, rq := range c.Requests {
			d, err := Dispatch(ctx, h.self, run, client(ctx), rq.Method, rq.Path, rq.Body)
			msg := ""
			switch {
			case err != nil:
				msg = err.Error()
			case !d.OK():
				msg = d.Problem()
			}
			if msg != "" {
				items[i].Status, items[i].Error = approval.ItemFailed, c.Partly(j, msg)
				failure = c.Tool + ": " + items[i].Error
				break
			}
			last = d.Body
		}
		if failure == "" {
			items[i].Status = approval.ItemDone
			if len(last) > 0 {
				_ = json.Unmarshal(last, &items[i].Result)
				items[i].Result = approval.NarrowResult(c.Tool, items[i].Result) // no recipients' addresses in the row
			}
		}
	}
	return items, failure
}

// stale closes approval a as stale (nothing ran; the requester can ask again) and answers 409 with why.
func (h *handlers) stale(ctx context.Context, a approval.Approval, p authz.Principal, why string) (approval.Approval, error) {
	a, err := h.o.Approvals.DecideApproval(ctx, a.OrgID, a.ID, approval.Stale, p.UserID)
	if err != nil {
		return a, approvalError(ctx, err)
	}
	a.Error = truncate(why, 1000)
	if err := h.o.Approvals.FinishApproval(ctx, a.OrgID, a.ID, approval.Stale, nil, a.Error); err != nil {
		slog.ErrorContext(ctx, "finish approval", "err", err)
	}
	h.auditApproval(ctx, a, "approval.stale", map[string]any{"error": a.Error})
	return a, problem(http.StatusConflict, "stale", "This changed since it was requested, so nothing ran ("+why+"). The requester can ask again.")
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func (h *handlers) auditApproval(ctx context.Context, a approval.Approval, action string, more map[string]any) {
	d := map[string]any{"kind": a.Kind, "tools": tools(a), "credential_type": a.CredType, "credential_id": a.CredID}
	for k, v := range more {
		d[k] = v
	}
	h.audit(ctx, audit.Event{OrgID: a.OrgID, Action: action, TargetType: "approval", TargetID: a.ID, Details: d})
}

func approvalError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, approval.ErrNotFound):
		return errNotFound("approval")
	case errors.Is(err, approval.ErrDecided):
		return problem(http.StatusConflict, "decided", "this approval is no longer open")
	}
	slog.ErrorContext(ctx, "approvals", "err", err)
	return huma.Error500InternalServerError("approvals failed")
}

// approvalView is a as the API shows it to p.
func (h *handlers) approvalView(ctx context.Context, p authz.Principal, a approval.Approval) Approval {
	v := Approval{ID: a.ID, OrgID: a.OrgID, Kind: a.Kind, Status: a.Status, Title: a.Title, Rationale: a.Rationale,
		Evidence: a.Evidence, Changes: make([]ApprovalChange, len(a.Changes)), Destructive: a.Destructive, StepUp: a.StepUp(), Result: a.Result,
		Error: a.Error, CreatedAt: a.CreatedAt, ExpiresAt: a.ExpiresAt, DecidedAt: a.DecidedAt, DecidedBy: a.DecidedBy,
		Requester: ApprovalRequester{CredentialType: string(a.CredType), CredentialID: a.CredID, UserID: a.UserID,
			ServiceAccountID: a.ServiceAccountID, Name: a.ClientID}}
	if v.Evidence == nil {
		v.Evidence = []approval.Evidence{}
	}
	for i, c := range a.Changes {
		v.Changes[i] = ApprovalChange{Tool: c.Tool, Perm: string(c.Perm), Destructive: c.Destructive, Diff: c.Diff}
	}
	if a.ServiceAccountID != 0 && h.o.IAM != nil {
		if sa, err := h.o.IAM.ServiceAccount(authz.WithTenant(ctx, a.OrgID), a.OrgID, a.ServiceAccountID); err == nil {
			v.Requester.Name, v.Requester.Kind, v.Requester.Group = sa.Name, sa.Kind, sa.Group
		}
	}
	v.Requester.Name = strings.TrimSpace(v.Requester.Name)
	v.CanDecide = a.Status == approval.Open && h.mayDecide(ctx, p, a)
	return v
}

// approvalPage is a as the approval page shows it to p (a browser session): approvalView, and the recipients its
// diffs refer to named with p's own rights now (MCP concept §12: the approver sees names, the requester's diff stays
// as it was). Members by name and email only with members:read, channels by name, kind and host with org:read;
// anything else stays unnamed, and the page shows the diff's own value.
func (h *handlers) approvalPage(ctx context.Context, p authz.Principal, a approval.Approval) Approval {
	v := h.approvalView(ctx, p, a)
	refs := map[string]bool{}
	for _, c := range a.Changes {
		for _, f := range c.Diff.Fields {
			for _, r := range append(slices.Clone(f.BeforeRefs), f.AfterRefs...) {
				refs[r] = true
			}
		}
	}
	if len(refs) == 0 {
		return v
	}
	v.Resolved = map[string]string{}
	octx, org := authz.WithTenant(ctx, a.OrgID), authz.Org(a.OrgID)
	if h.o.IAM != nil && authz.Decide(p, authz.MembersRead, org).Allowed() {
		ms, err := h.o.IAM.Members(octx, a.OrgID)
		if err != nil {
			slog.WarnContext(ctx, "approval page: list members", "err", err)
		}
		for _, m := range ms {
			if ref := "member:" + itoa(m.User.ID); refs[ref] {
				v.Resolved[ref] = m.User.Email
				if name := strings.TrimSpace(m.User.Name); name != "" {
					v.Resolved[ref] = name + " (" + m.User.Email + ")"
				}
			}
		}
	}
	if h.o.Notify != nil && authz.Decide(p, authz.OrgRead, org).Allowed() {
		cs, err := h.o.Notify.Store.ListChannels(octx, a.OrgID)
		if err != nil {
			slog.WarnContext(ctx, "approval page: list channels", "err", err)
		}
		for _, c := range cs {
			if ref := "channel:" + itoa(c.ID); refs[ref] {
				v.Resolved[ref] = c.Name + " (" + c.Kind + ", " + c.Host + ")"
			}
		}
	}
	return v
}

// approvedInvite invites as the approver (an approved invite_member): adnek emails the invitation now, never earlier,
// and the result names the invitation without its link (the requesting client reads it through get_approval).
func (h *handlers) approvedInvite(ctx context.Context, run authz.Principal, orgID uint32, in approval.Invite) (map[string]any, error) {
	approver := run
	approver.Agent = nil // the requester's role was checked when the change was planned again (approval.InviteRoleOK)
	grants := make([]iam.InvitedSiteGrant, len(in.Sites))
	for i, s := range in.Sites {
		grants[i] = iam.InvitedSiteGrant{SiteID: s.SiteID, Role: s.Role}
	}
	inv, _, err := h.invite(ctx, approver, iam.NewInvitation{OrgID: orgID, Email: in.Email, Role: in.Role, SiteGrants: grants}, true,
		map[string]any{"via": "mcp_approval"})
	if err != nil {
		return nil, err
	}
	return map[string]any{"invitation_id": inv.ID, "email": inv.Email, "role": inv.Role, "delivery": inv.Delivery,
		"expires_at": inv.ExpiresAt}, nil
}
