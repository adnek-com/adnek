package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// Ingest tokens for MCP clients (MCP concept §7 request_ingest_token, §3 principle 5): the client asks, a person
// approves in adnek, and approving runs the service-token flow as that person: a service token with only ingest:write
// on one site, on the org's "Server-side tracking" service account (created when missing). The secret goes into the
// approver's answer once; the approval's stored result, get_approval and the audit log carry only its id.

// IngestServiceAccount is the name of the service account the ingest tokens of approved MCP requests belong to.
const IngestServiceAccount = "Server-side tracking"

// createIngestToken creates the token of an approved request_ingest_token as the approver of run and puts its secret
// in out. The returned result is what may be stored and shown to the client: ids and the variable name, no secret.
func (h *handlers) createIngestToken(ctx context.Context, run authz.Principal, orgID uint32, t approval.IngestToken, out **IngestTokenSecret) (map[string]any, error) {
	approver := run
	approver.Agent = nil // the requester never holds these permissions: the approver runs the flow (checked in approve)
	if h.o.IAM == nil {
		return nil, errors.New("user management is not available")
	}
	list, err := h.o.IAM.ServiceAccounts(ctx, orgID)
	if err != nil {
		slog.ErrorContext(ctx, "list service accounts", "err", err)
		return nil, errors.New("could not read the service accounts")
	}
	var sa iam.ServiceAccount
	for _, s := range list {
		if s.Name == IngestServiceAccount && s.Kind == "integration" && s.DisabledAt == nil {
			sa = s
			break
		}
	}
	if sa.ID == 0 {
		sa, err = h.o.IAM.CreateServiceAccount(ctx, approver, iam.NewServiceAccount{OrgID: orgID, Name: IngestServiceAccount,
			Description: "Ingest tokens approved for AI clients (MCP request_ingest_token); each token is limited to ingest:write on one site.",
			Kind:        "integration", Role: authz.RoleAdmin})
		if err != nil {
			return nil, fmt.Errorf("could not create the service account %q: %w", IngestServiceAccount, err)
		}
		h.audit(ctx, audit.Event{OrgID: orgID, Action: "service_account.created", TargetType: "service_account", TargetID: itoa(sa.ID),
			Details: map[string]any{"role": sa.Role, "kind": sa.Kind, "via": "approval"}})
	}
	plain, tok, err := h.o.IAM.CreateServiceToken(ctx, approver, sa.ID, iam.TokenRequest{OrgID: orgID, Name: t.Name,
		Scopes: []authz.Permission{authz.IngestWrite}, SiteIDs: []uint32{t.SiteID}})
	if err != nil {
		return nil, fmt.Errorf("could not create the token: %w", err)
	}
	h.audit(ctx, audit.Event{OrgID: orgID, SiteID: t.SiteID, Action: "token.created", TargetType: "token", TargetID: itoa(tok.ID),
		Details: tokenAudit(tok, map[string]any{"service_account_id": sa.ID, "via": "approval"})})
	*out = &IngestTokenSecret{ID: tok.ID, ServiceAccountID: sa.ID, Name: tok.Name, SiteID: t.SiteID, EnvVar: approval.IngestTokenEnv,
		Token: plain, ExpiresAt: tok.ExpiresAt}
	return map[string]any{"token_id": tok.ID, "service_account_id": sa.ID, "name": tok.Name, "site_id": t.SiteID,
		"scopes": []string{string(authz.IngestWrite)}, "env_var": approval.IngestTokenEnv, "expires_at": tok.ExpiresAt,
		"note": "the secret was shown once to the approver in adnek; they put it into " + approval.IngestTokenEnv + " themselves"}, nil
}
