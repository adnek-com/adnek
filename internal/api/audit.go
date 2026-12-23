package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/sync/singleflight"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/csvsafe"
)

// AuditLog reads an org's audit events (internal/storage/postgres).
type AuditLog interface {
	ListAuditEvents(ctx context.Context, f audit.Filter) ([]audit.Record, error)
	// AuditOrgs lists every org by name for the instance-wide view's filter (instance admins only).
	AuditOrgs(ctx context.Context) ([]audit.Org, error)
	// VerifyAuditChain checks the hash chain of an org's audit events (0: the instance-level events).
	VerifyAuditChain(ctx context.Context, orgID uint32) (audit.ChainStatus, error)
}

// AuditVerifyOutput is the response of verifyAuditEvents and verifyInstanceAuditEvents.
type AuditVerifyOutput struct {
	Body struct {
		OK        bool             `json:"ok" doc:"The chain is intact"`
		Events    int64            `json:"events" doc:"Chained events checked; events from before the upgrade that introduced the chain are not chained"`
		Head      string           `json:"head,omitempty" doc:"Hex SHA-256 of the newest event. Kept elsewhere, it proves later that the log was not rewritten"`
		Break     *AuditChainBreak `json:"break,omitempty" doc:"The first event that does not verify"`
		CheckedAt time.Time        `json:"checked_at" doc:"When the chain was walked; a result is reused for up to 5 minutes"`
	}
}

// AuditChainBreak is where a hash chain stops verifying.
type AuditChainBreak struct {
	OrgID      uint32          `json:"org_id,omitempty" doc:"The chain's organization; absent for the instance-level chain"`
	Seq        int64           `json:"seq" doc:"Position in the chain"`
	EventID    int64           `json:"event_id,omitempty" doc:"The event; absent when it is missing"`
	OccurredAt *time.Time      `json:"occurred_at,omitempty"`
	Event      *AuditEventInfo `json:"event,omitempty" doc:"The event as stored now, when it still exists"`
	Reason     string          `json:"reason" enum:"altered,unlinked,missing,truncated" doc:"altered: the event was changed; unlinked: it does not follow the event before it; missing: events within retention before it were deleted; truncated: the newest events were deleted"`
}

// auditVerifyTTL is how long a chain's check result is reused (per process): the check reads every chained event.
const auditVerifyTTL = 5 * time.Minute

// chainChecks caches VerifyAuditChain per chain and runs one check per chain at a time.
type chainChecks struct {
	mu     sync.Mutex
	m      map[uint32]chainCheck // ponytail: one entry per chain checked, never evicted; bounded by the org count
	flight singleflight.Group
}

type chainCheck struct {
	at time.Time
	st audit.ChainStatus
}

// verifyChain checks org's chain (0: the instance-level one), at most once per auditVerifyTTL. Callers have been
// authorized for that chain, so they share the result.
func (h *handlers) verifyChain(ctx context.Context, org uint32) (chainCheck, error) {
	c := &h.chains
	c.mu.Lock()
	e, ok := c.m[org]
	c.mu.Unlock()
	if ok && time.Since(e.at) < auditVerifyTTL {
		return e, nil
	}
	v, err, _ := c.flight.Do(strconv.FormatUint(uint64(org), 10), func() (any, error) {
		st, err := h.o.AuditLog.VerifyAuditChain(context.WithoutCancel(ctx), org)
		if err != nil {
			return nil, err
		}
		e := chainCheck{at: time.Now(), st: st}
		c.mu.Lock()
		if c.m == nil {
			c.m = map[uint32]chainCheck{}
		}
		c.m[org] = e
		c.mu.Unlock()
		return e, nil
	})
	if err != nil {
		return chainCheck{}, err
	}
	return v.(chainCheck), nil //nolint:forcetypeassert // the func above returns a chainCheck
}

// auditVerify checks org's chain (0: the instance-level one) and reports its first break, with the broken event when
// it still exists. allOrgs: ctx may read every org (the instance-wide view).
func (h *handlers) auditVerify(ctx context.Context, org uint32, allOrgs bool) (*AuditVerifyOutput, error) {
	c, err := h.verifyChain(ctx, org)
	if err != nil {
		slog.ErrorContext(ctx, "verify audit chain", "org_id", org, "err", err)
		return nil, huma.Error500InternalServerError("could not verify the audit log")
	}
	out := &AuditVerifyOutput{}
	out.Body.Events, out.Body.CheckedAt = c.st.Events, c.at
	if len(c.st.Head) > 0 {
		out.Body.Head = hex.EncodeToString(c.st.Head)
	}
	if b := c.st.Break; b != nil {
		out.Body.Break = &AuditChainBreak{OrgID: b.OrgID, Seq: b.Seq, EventID: b.EventID, Reason: b.Reason}
		if !b.OccurredAt.IsZero() {
			at := b.OccurredAt
			out.Body.Break.OccurredAt = &at
			// The one event at (at, id): the list's cursor is exclusive, so it starts just after it.
			recs, err := h.o.AuditLog.ListAuditEvents(ctx, audit.Filter{OrgID: org, AllOrgs: allOrgs, From: at,
				To: at.Add(time.Microsecond), BeforeAt: at, BeforeID: b.EventID + 1, Limit: 1})
			if err != nil {
				slog.ErrorContext(ctx, "load broken audit event", "org_id", org, "err", err)
			} else if len(recs) == 1 && recs[0].ID == b.EventID {
				ev := auditInfo(recs[0])
				out.Body.Break.Event = &ev
			}
		}
	}
	out.Body.OK = out.Body.Break == nil
	return out, nil
}

const (
	auditMaxRange    = 366 * 24 * time.Hour
	auditDefaultSpan = 30 * 24 * time.Hour
	// ponytail: the export is built in memory and capped; stream it page by page if orgs need more per file.
	auditExportMax = 10_000
)

// AuditFilterParams are the filters of the audit log and its export.
type AuditFilterParams struct {
	OrgID uint32 `path:"org_id" doc:"Organization id"`
	AuditQuery
}

// AuditQuery are the filters shared by the org and the instance-wide audit log.
type AuditQuery struct {
	From       time.Time `query:"from" doc:"Start, inclusive (RFC 3339). Default: 30 days before to"`
	To         time.Time `query:"to" doc:"End, exclusive (RFC 3339). Default: now. At most 366 days after from"`
	ActorType  string    `query:"actor_type" enum:"user,service_account,staff,cli,system,anonymous"`
	ActorID    int64     `query:"actor_id" minimum:"0" doc:"User or service account id (with actor_type)"`
	Actor      string    `query:"actor" maxLength:"200" doc:"Part of the actor's email or name, case-insensitive"`
	TokenID    int64     `query:"token_id" minimum:"0" doc:"Events made with this API token"`
	GrantID    int64     `query:"grant_id" minimum:"0" doc:"Events made through this OAuth grant (connected app)"`
	Action     string    `query:"action" maxLength:"100" pattern:"^[a-z_.]*$" doc:"Action id or prefix, e.g. member. or token.created"`
	TargetType string    `query:"target_type" maxLength:"50" doc:"e.g. user, token, invitation, service_account, site"`
	TargetID   string    `query:"target_id" maxLength:"200"`
	SiteID     uint32    `query:"site_id"`
	Outcome    []string  `query:"outcome" enum:"success,denied,failure" doc:"One or more, comma-separated (denied,failure: everything that did not succeed)"`
}

// AuditEventsInput is the request of listAuditEvents.
type AuditEventsInput struct {
	AuditFilterParams
	AuditPage
}

// AuditPage selects a page of the audit log.
type AuditPage struct {
	Cursor string `query:"cursor" maxLength:"100" doc:"next_cursor of the previous page"`
	Limit  int    `query:"limit" minimum:"1" maximum:"100" default:"50"`
}

// AuditExportInput is the request of exportAuditEvents.
type AuditExportInput struct {
	AuditFilterParams
	Format string `query:"format" enum:"csv" default:"csv"`
}

// AuditActor is who acted, with which credential.
type AuditActor struct {
	Type           string `json:"type" enum:"user,service_account,staff,cli,system,anonymous"`
	ID             int64  `json:"id,omitempty" doc:"User or service account id"`
	Label          string `json:"label" doc:"Email or name at the time of the event"`
	Name           string `json:"name" doc:"Current name of the user or service account; empty once deleted"`
	CredentialType string `json:"credential_type,omitempty" doc:"session, personal_token, service_token, oauth, legacy_token, …"`
	CredentialID   int64  `json:"credential_id,omitempty" doc:"Session or token id"`
	OAuthClientID  string `json:"oauth_client_id,omitempty" doc:"The OAuth client (MCP app) that acted"`
}

// AuditEventInfo is one audit log entry.
type AuditEventInfo struct {
	ID         int64          `json:"id"`
	OccurredAt time.Time      `json:"occurred_at"`
	OrgID      uint32         `json:"org_id,omitempty" doc:"The event's organization; absent for instance-level events"`
	OrgName    string         `json:"org_name,omitempty" doc:"Current name of that organization; absent once it is deleted"`
	Actor      AuditActor     `json:"actor"`
	Action     string         `json:"action" doc:"e.g. member.role_changed, token.created, authz.denied"`
	TargetType string         `json:"target_type,omitempty"`
	TargetID   string         `json:"target_id,omitempty"`
	SiteID     uint32         `json:"site_id,omitempty"`
	Outcome    string         `json:"outcome" enum:"success,denied,failure"`
	IP         string         `json:"ip,omitempty" doc:"Client address; reduced to its /24 (IPv4) or /48 (IPv6) network after 30 days"`
	UserAgent  string         `json:"user_agent,omitempty" doc:"Browser and OS family only"`
	RequestID  string         `json:"request_id,omitempty"`
	Details    map[string]any `json:"details" nullable:"false" doc:"Action-specific facts; secrets are redacted"`
}

// AuditEventsOutput is the response of listAuditEvents.
type AuditEventsOutput struct {
	Body struct {
		Events     []AuditEventInfo `json:"events" nullable:"false"`
		NextCursor string           `json:"next_cursor,omitempty" doc:"Pass as cursor for older events; absent on the last page"`
	}
}

// AuditExportOutput is the CSV export.
type AuditExportOutput struct {
	ContentType        string `header:"Content-Type"`
	ContentDisposition string `header:"Content-Disposition"`
	Truncated          string `header:"X-adnek-Truncated" doc:"true when the export stopped at 10,000 rows; narrow the range"`
	Body               []byte
}

func registerAudit(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "listAuditEvents", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/audit-events",
		Summary: "List the organization's audit log", Tags: []string{"audit"},
		Description: "Security-relevant events (sign-ins, IAM changes, tokens, policies, site changes, denied writes), newest " +
			"first. Pages of up to 100 via next_cursor. The range defaults to the last 30 days and spans at most 366 days.",
	}, string(authz.AuditRead), false), func(ctx context.Context, in *AuditEventsInput) (*AuditEventsOutput, error) {
		f, err := h.auditFilter(ctx, in.AuditFilterParams)
		if err != nil {
			return nil, err
		}
		return h.auditPage(ctx, f, in.AuditPage)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "exportAuditEvents", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/audit-events/export",
		Summary: "Export the organization's audit log as CSV", Tags: []string{"audit"},
		Description: "The same filters as listAuditEvents, newest first, at most 10,000 rows (X-adnek-Truncated: true when cut). " +
			"Cells starting with = + - @, tab or CR are prefixed with ' so spreadsheets do not run them as formulas.",
		Responses: map[string]*huma.Response{"200": {Description: "CSV, one row per event",
			Content: map[string]*huma.MediaType{"text/csv": {Schema: &huma.Schema{Type: "string"}}}}},
	}, string(authz.AuditRead), false), func(ctx context.Context, in *AuditExportInput) (*AuditExportOutput, error) {
		f, err := h.auditFilter(ctx, in.AuditFilterParams)
		if err != nil {
			return nil, err
		}
		return h.auditExport(ctx, f, fmt.Sprint(f.OrgID))
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "verifyAuditEvents", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/audit-events/verify",
		Summary: "Verify the organization's audit log", Tags: []string{"audit"},
		Description: "Walks the organization's hash chain of audit events and reports the first event that was changed, " +
			"moved or deleted. Gaps left by the retention purge are not breaks. Reads every chained event: seconds on a large log.",
	}, string(authz.AuditRead), false), func(ctx context.Context, in *OrgInput) (*AuditVerifyOutput, error) {
		if _, err := h.require(ctx, authz.AuditRead, authz.Org(in.OrgID)); err != nil {
			return nil, err
		}
		if h.o.AuditLog == nil {
			return nil, huma.Error503ServiceUnavailable("the audit log is not available")
		}
		return h.auditVerify(ctx, in.OrgID, false)
	})
}

// auditPage loads one page of f (org or instance-wide) with its next_cursor.
func (h *handlers) auditPage(ctx context.Context, f audit.Filter, pg AuditPage) (*AuditEventsOutput, error) {
	if pg.Cursor != "" {
		var err error
		if f.BeforeAt, f.BeforeID, err = decodeAuditCursor(pg.Cursor); err != nil {
			return nil, huma.Error422UnprocessableEntity("invalid cursor")
		}
	}
	f.Limit = pg.Limit + 1
	recs, err := h.o.AuditLog.ListAuditEvents(ctx, f)
	if err != nil {
		slog.ErrorContext(ctx, "list audit events", "err", err)
		return nil, huma.Error500InternalServerError("could not load the audit log")
	}
	out := &AuditEventsOutput{}
	if len(recs) > pg.Limit {
		recs = recs[:pg.Limit]
		last := recs[len(recs)-1]
		out.Body.NextCursor = encodeAuditCursor(last.OccurredAt, last.ID)
	}
	out.Body.Events = make([]AuditEventInfo, len(recs))
	for i, r := range recs {
		out.Body.Events[i] = auditInfo(r)
	}
	return out, nil
}

// auditExport is the CSV of f; the instance-wide export (f.AllOrgs) adds org columns. name goes into the file name.
func (h *handlers) auditExport(ctx context.Context, f audit.Filter, name string) (*AuditExportOutput, error) {
	f.Limit = auditExportMax + 1
	recs, err := h.o.AuditLog.ListAuditEvents(ctx, f)
	if err != nil {
		slog.ErrorContext(ctx, "export audit events", "err", err)
		return nil, huma.Error500InternalServerError("could not export the audit log")
	}
	out := &AuditExportOutput{ContentType: "text/csv; charset=utf-8",
		ContentDisposition: fmt.Sprintf(`attachment; filename="adnek-audit-%s-%s.csv"`, name, f.To.UTC().Format("20060102"))}
	if len(recs) > auditExportMax {
		recs, out.Truncated = recs[:auditExportMax], "true"
	}
	out.Body = auditCSV(recs, f.AllOrgs)
	return out, nil
}

// auditFilter authorizes audit:read on the org (404 for non-members, 403 for members without it) and validates the
// time range.
func (h *handlers) auditFilter(ctx context.Context, in AuditFilterParams) (audit.Filter, error) {
	if _, err := h.require(ctx, authz.AuditRead, authz.Org(in.OrgID)); err != nil {
		return audit.Filter{}, err
	}
	return h.auditRange(in.OrgID, in.AuditQuery)
}

// auditRange validates the time range and builds the filter of q for orgID (0 with AllOrgs: every org).
func (h *handlers) auditRange(orgID uint32, in AuditQuery) (audit.Filter, error) {
	if h.o.AuditLog == nil {
		return audit.Filter{}, huma.Error503ServiceUnavailable("the audit log is not available")
	}
	to, from := in.To, in.From
	if to.IsZero() {
		to = time.Now()
	}
	if from.IsZero() {
		from = to.Add(-auditDefaultSpan)
	}
	if !from.Before(to) {
		return audit.Filter{}, huma.Error422UnprocessableEntity("from must be before to")
	}
	if to.Sub(from) > auditMaxRange {
		return audit.Filter{}, huma.Error422UnprocessableEntity("the range spans at most 366 days")
	}
	return audit.Filter{OrgID: orgID, From: from, To: to, ActorType: in.ActorType, ActorID: in.ActorID,
		Actor: strings.TrimSpace(in.Actor), TokenID: in.TokenID, GrantID: in.GrantID, ActionPrefix: in.Action, TargetType: in.TargetType,
		TargetID: in.TargetID, SiteID: in.SiteID, Outcomes: in.Outcome}, nil
}

func auditInfo(r audit.Record) AuditEventInfo {
	return AuditEventInfo{ID: r.ID, OccurredAt: r.OccurredAt, OrgID: r.OrgID, OrgName: r.OrgName, Action: r.Action, TargetType: r.TargetType, TargetID: r.TargetID,
		SiteID: r.SiteID, Outcome: r.Outcome, IP: r.IP, UserAgent: r.UserAgent, RequestID: r.RequestID,
		Details: sanitizeDetails(r.Details),
		Actor: AuditActor{Type: r.ActorType, ID: r.ActorID, Label: r.ActorLabel, Name: r.ActorName,
			CredentialType: r.CredentialType, CredentialID: r.CredentialID, OAuthClientID: r.OAuthClientID}}
}

// The cursor is the (occurred_at, id) of the last row: "<unix microseconds>.<id>", base64url. Postgres keeps
// microseconds, so the keyset comparison is exact.
func encodeAuditCursor(at time.Time, id int64) string {
	return base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, "%d.%d", at.UnixMicro(), id))
}

func decodeAuditCursor(s string) (time.Time, int64, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return time.Time{}, 0, err
	}
	us, id, ok := strings.Cut(string(b), ".")
	if !ok {
		return time.Time{}, 0, fmt.Errorf("cursor: no id")
	}
	micros, err := strconv.ParseInt(us, 10, 64)
	if err != nil {
		return time.Time{}, 0, err
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}, 0, fmt.Errorf("cursor: bad id")
	}
	return time.UnixMicro(micros), n, nil
}

// secretKey and tokenLike find values that must never be shown, should a writer ever put one into details. tokenLike
// covers every secret prefix (legacy adk_, personal p, service s, OAuth access o and refresh r, dashboard share d,
// embed e; base64url and a .signature included); the publishable adkw_ key and the adkc_ client id are not secret.
var (
	secretKey = regexp.MustCompile(`(?i)^(password|secret|token|token_hash|code|recovery_codes?|attempt_token|api_key|key)$`)
	tokenLike = regexp.MustCompile(`\badk[psorde]?_[\w.-]{8,}`)
)

const maxDetailString = 500

// sanitizeDetails redacts secret-named keys and token-like strings and caps long strings (details are written by
// adnek itself, so this is defence in depth, not a parser for user input).
func sanitizeDetails(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if secretKey.MatchString(k) {
			out[k] = "[redacted]"
			continue
		}
		out[k] = sanitizeValue(v)
	}
	return out
}

func sanitizeValue(v any) any {
	switch x := v.(type) {
	case string:
		x = tokenLike.ReplaceAllString(x, "[redacted]")
		if len(x) > maxDetailString {
			x = strings.ToValidUTF8(x[:maxDetailString], "") + "…"
		}
		return x
	case map[string]any:
		return sanitizeDetails(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = sanitizeValue(e)
		}
		return out
	}
	return v
}

// csvCell neutralises spreadsheet formulas (CSV injection): cells starting with = + - @, tab or CR get a leading '.
var csvCell = csvsafe.Cell

// auditCSV writes one row per event; withOrg (the instance-wide export) adds org_id and org_name after occurred_at.
func auditCSV(recs []audit.Record, withOrg bool) []byte {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	orgCols := func(row []string, id, name string) []string {
		if !withOrg {
			return row
		}
		return append([]string{row[0], id, name}, row[1:]...)
	}
	_ = w.Write(orgCols([]string{"occurred_at", "actor_type", "actor_id", "actor", "actor_name", "credential_type", "credential_id",
		"oauth_client_id", "action", "target_type", "target_id", "site_id", "outcome", "ip", "user_agent", "request_id", "details"}, "org_id", "org_name"))
	id := func(n int64) string {
		if n == 0 {
			return ""
		}
		return strconv.FormatInt(n, 10)
	}
	for _, r := range recs {
		details, _ := json.Marshal(sanitizeDetails(r.Details))
		row := []string{r.OccurredAt.UTC().Format(time.RFC3339Nano), r.ActorType, id(r.ActorID), r.ActorLabel, r.ActorName,
			r.CredentialType, id(r.CredentialID), r.OAuthClientID, r.Action, r.TargetType, r.TargetID, id(int64(r.SiteID)),
			r.Outcome, r.IP, r.UserAgent, r.RequestID, string(details)}
		row = orgCols(row, id(int64(r.OrgID)), r.OrgName)
		for i := range row {
			row[i] = csvCell(row[i])
		}
		_ = w.Write(row)
	}
	w.Flush()
	return buf.Bytes()
}
