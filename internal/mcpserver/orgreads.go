package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/authz"
)

// The organization-state reads of P2 (MCP concept §7 Zustand, §9 "IAM lesen"): members with masked email addresses
// and the audit log without client addresses. Both are off by default: their permissions (members:read, audit:read)
// are outside the default MCP scope ceiling, so filterTools hides them until an owner ticks "Organization state".

const (
	listMembersDescription = "List the members of your organization: name, role, site roles, whether they use two-factor authentication, when they joined and last signed in. " +
		"Email addresses are masked (a***@example.com); never addresses, tokens or sessions. Needs members:read in the organization's MCP policy."
	listAuditDescription = "List the organization's audit log, newest first (up to 100 per page; next_cursor for older ones): sign-ins, member and token changes, policy and configuration changes, MCP tool calls and approvals. " +
		"Filter by action (an id or prefix, e.g. goal. or mcp.tool_called), credential (credential_type and credential_id, as get_access shows them), actor and time (since/until, RFC 3339; default the last 30 days). " +
		"Never client addresses; email addresses are masked. Needs audit:read in the organization's MCP policy."
)

// MemberInfo is one member as list_members shows it.
type MemberInfo struct {
	UserID      int64        `json:"user_id"`
	Name        string       `json:"name"`
	Email       string       `json:"email" jsonschema:"Masked: the first character and the domain."`
	Role        string       `json:"role"`
	Sites       []MemberSite `json:"sites" jsonschema:"Site roles of members whose org role grants no site access."`
	VisitorData bool         `json:"visitor_data"`
	MFA         bool         `json:"mfa"`
	Disabled    bool         `json:"disabled"`
	JoinedAt    time.Time    `json:"joined_at"`
	LastLoginAt *time.Time   `json:"last_login_at"`
}

// MemberSite is a member's role on one site.
type MemberSite struct {
	SiteID uint32 `json:"site_id"`
	Role   string `json:"role"`
}

// MembersOutput is the result of list_members.
type MembersOutput struct {
	Members []MemberInfo `json:"members"`
}

func (t tools) listMembers(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, MembersOutput, error) {
	p, err := principal(req)
	if err != nil {
		return nil, MembersOutput{}, err
	}
	if d := authz.Decide(p, authz.MembersRead, authz.Org(p.OrgID)); !d.Allowed() {
		return nil, MembersOutput{}, denied(d, 0)
	}
	list, err := t.o.State.ListMembers(ctx, p.OrgID)
	if err != nil {
		slog.ErrorContext(ctx, "list members", "err", err)
		return nil, MembersOutput{}, errors.New("could not list the members")
	}
	out := MembersOutput{Members: make([]MemberInfo, len(list))}
	for i, m := range list {
		mi := MemberInfo{UserID: m.User.ID, Name: clean(m.User.Name), Email: maskEmail(m.User.Email), Role: string(m.Role),
			Sites: []MemberSite{}, VisitorData: m.VisitorData, MFA: m.HasMFA, Disabled: m.User.Status != "active",
			JoinedAt: m.CreatedAt, LastLoginAt: m.User.LastLoginAt}
		for _, g := range m.SiteGrants {
			mi.Sites = append(mi.Sites, MemberSite{SiteID: g.SiteID, Role: string(g.Role)})
		}
		out.Members[i] = mi
	}
	return nil, out, nil
}

// maskEmail keeps the first character of the local part and the domain: alice@example.com is a***@example.com.
func maskEmail(s string) string {
	local, domain, ok := strings.Cut(s, "@")
	if !ok || local == "" {
		return "***"
	}
	r := []rune(local)
	return string(r[0]) + "***@" + domain
}

// emailLike finds email addresses in free text (audit labels and details).
var emailLike = regexp.MustCompile(`[^\s@"<>(),;:]+@[^\s@"<>(),;:]+\.[^\s@"<>(),;:]+`)

// AuditInput is the argument of list_audit_events.
type AuditInput struct {
	Action         string `json:"action,omitempty" jsonschema:"An action id or prefix, e.g. goal. or mcp.tool_called."`
	CredentialType string `json:"credential_type,omitempty" jsonschema:"With credential_id: oauth (an OAuth connection), personal_token or service_token."`
	CredentialID   int64  `json:"credential_id,omitempty" jsonschema:"The token or OAuth connection id."`
	ActorType      string `json:"actor_type,omitempty" jsonschema:"user, service_account, cli, system or anonymous."`
	ActorID        int64  `json:"actor_id,omitempty" jsonschema:"With actor_type: the user or service account id."`
	SiteID         uint32 `json:"site_id,omitempty" jsonschema:"Only events of this site."`
	Outcome        string `json:"outcome,omitempty" jsonschema:"success, denied or failure."`
	Since          string `json:"since,omitempty" jsonschema:"Start, an RFC 3339 time (default: 30 days before until)."`
	Until          string `json:"until,omitempty" jsonschema:"End, an RFC 3339 time, exclusive (default: now; at most 366 days after since)."`
	Limit          int    `json:"limit,omitempty" jsonschema:"Events per page, 1-100 (default 50)."`
	Cursor         string `json:"cursor,omitempty" jsonschema:"next_cursor of the previous page."`
}

// AuditActor is who acted.
type AuditActor struct {
	Type           string `json:"type"`
	ID             int64  `json:"id,omitempty"`
	Name           string `json:"name" jsonschema:"The user's or service account's name; a masked email address when it has none."`
	CredentialType string `json:"credential_type,omitempty"`
	CredentialID   int64  `json:"credential_id,omitempty"`
	OAuthClientID  string `json:"oauth_client_id,omitempty"`
}

// AuditEvent is one audit log entry without the client address.
type AuditEvent struct {
	ID         int64          `json:"id"`
	OccurredAt time.Time      `json:"occurred_at"`
	Action     string         `json:"action"`
	Outcome    string         `json:"outcome"`
	Actor      AuditActor     `json:"actor"`
	TargetType string         `json:"target_type,omitempty"`
	TargetID   string         `json:"target_id,omitempty"`
	SiteID     uint32         `json:"site_id,omitempty"`
	RequestID  string         `json:"request_id,omitempty"`
	Details    map[string]any `json:"details"`
}

// AuditOutput is the result of list_audit_events.
type AuditOutput struct {
	Events     []AuditEvent `json:"events"`
	NextCursor string       `json:"next_cursor,omitempty"`
}

func (t tools) listAuditEvents(ctx context.Context, req *mcp.CallToolRequest, in AuditInput) (*mcp.CallToolResult, AuditOutput, error) {
	p, err := principal(req)
	if err != nil {
		return nil, AuditOutput{}, err
	}
	if d := authz.Decide(p, authz.AuditRead, authz.Org(p.OrgID)); !d.Allowed() {
		return nil, AuditOutput{}, denied(d, 0)
	}
	if err := auditWindow(p, &in, time.Now()); err != nil {
		return nil, AuditOutput{}, err
	}
	q := url.Values{}
	for k, v := range map[string]string{"action": in.Action, "actor_type": in.ActorType, "outcome": in.Outcome, "from": in.Since,
		"to": in.Until, "cursor": in.Cursor} {
		if v != "" {
			q.Set(k, v)
		}
	}
	for k, v := range map[string]int64{"actor_id": in.ActorID, "site_id": int64(in.SiteID), "limit": int64(in.Limit)} {
		if v != 0 {
			q.Set(k, strconv.FormatInt(v, 10))
		}
	}
	switch in.CredentialType {
	case "":
	case string(authz.CredOAuth), string(authz.CredPersonalToken), string(authz.CredServiceToken):
		if in.CredentialID <= 0 {
			return nil, AuditOutput{}, errors.New("credential_type needs credential_id")
		}
	}
	switch in.CredentialType {
	case "":
	case string(authz.CredOAuth):
		q.Set("grant_id", strconv.FormatInt(in.CredentialID, 10))
	case string(authz.CredPersonalToken), string(authz.CredServiceToken):
		q.Set("token_id", strconv.FormatInt(in.CredentialID, 10))
	default:
		return nil, AuditOutput{}, errors.New("credential_type must be oauth, personal_token or service_token")
	}
	// The REST endpoint checks audit:read (and the MCP policy, Via = mcp), the range and the cursor.
	var page api.AuditEventsOutput
	if err := t.get(ctx, p, "/api/v1/orgs/"+strconv.FormatUint(uint64(p.OrgID), 10)+"/audit-events?"+q.Encode(), &page.Body); err != nil {
		return nil, AuditOutput{}, err
	}
	out := AuditOutput{Events: make([]AuditEvent, len(page.Body.Events)), NextCursor: page.Body.NextCursor}
	for i, e := range page.Body.Events { // never IP, user agent or email addresses
		name := e.Actor.Name
		if name == "" {
			name = e.Actor.Label
		}
		out.Events[i] = AuditEvent{ID: e.ID, OccurredAt: e.OccurredAt, Action: e.Action, Outcome: e.Outcome, TargetType: e.TargetType,
			TargetID: maskText(e.TargetID), SiteID: e.SiteID, RequestID: e.RequestID, Details: maskDetails(e.Details),
			Actor: AuditActor{Type: e.Actor.Type, ID: e.Actor.ID, Name: maskText(name), CredentialType: e.Actor.CredentialType,
				CredentialID: e.Actor.CredentialID, OAuthClientID: e.Actor.OAuthClientID}}
	}
	return nil, out, nil
}

// maskText masks the email addresses in s.
func maskText(s string) string { return emailLike.ReplaceAllStringFunc(s, maskEmail) }

// maskDetails masks email addresses and drops network addresses (ip, allowed_cidrs, ...) in audit details.
func maskDetails(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if lk := strings.ToLower(k); lk == "ip" || strings.HasSuffix(lk, "_ip") || strings.Contains(lk, "cidr") || strings.Contains(lk, "address") {
			continue
		}
		out[k] = maskValue(v)
	}
	return out
}

func maskValue(v any) any {
	switch x := v.(type) {
	case string:
		return maskText(x)
	case map[string]any:
		return maskDetails(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = maskValue(e)
		}
		return out
	}
	return v
}

// auditWindow holds since..until to p's max_range_days (restrictions.go): a longer window is refused, a missing since
// starts max_range_days before until instead of 30 days. Malformed times are left to the REST endpoint.
func auditWindow(p authz.Principal, in *AuditInput, now time.Time) error {
	maxDays := p.Cred.Restrictions.MaxRangeDays
	if maxDays == 0 {
		return nil
	}
	until, err := time.Parse(time.RFC3339, in.Until)
	if in.Until == "" {
		until, err = now, nil
	}
	if err != nil {
		return nil
	}
	if in.Since == "" {
		in.Since = until.AddDate(0, 0, -min(maxDays, 30)).Format(time.RFC3339)
		return nil
	}
	if since, err := time.Parse(time.RFC3339, in.Since); err == nil && until.Sub(since) > time.Duration(maxDays)*24*time.Hour {
		return deniedError(fmt.Sprintf("since %s to until %s is more than %d days; this connection may query at most %d days at a time",
			in.Since, until.Format(time.RFC3339), maxDays, maxDays))
	}
	return nil
}
