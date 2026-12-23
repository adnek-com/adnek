package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
)

// The instance-admin surface: the instance-wide audit log. Only browser sessions of users with
// users.is_instance_admin reach it (authz.DecideInstance); everyone else gets 404, and the attempt is audited.

// InstanceAuditFilterParams are the filters of the instance-wide audit log.
type InstanceAuditFilterParams struct {
	OrgID uint32 `query:"org_id" doc:"Only this organization's events. Default: every organization and the instance-level events"`
	AuditQuery
}

// InstanceAuditEventsInput is the request of listInstanceAuditEvents.
type InstanceAuditEventsInput struct {
	InstanceAuditFilterParams
	AuditPage
}

// InstanceAuditExportInput is the request of exportInstanceAuditEvents.
type InstanceAuditExportInput struct {
	InstanceAuditFilterParams
	Format string `query:"format" enum:"csv" default:"csv"`
}

// InstanceAuditVerifyInput is the request of verifyInstanceAuditEvents.
type InstanceAuditVerifyInput struct {
	OrgID uint32 `query:"org_id" doc:"Only this organization's chain. Default: every chain"`
}

// InstanceOrg names an organization for the instance-wide audit log's filter.
type InstanceOrg struct {
	ID   uint32 `json:"id"`
	Name string `json:"name"`
}

// InstanceOrgsOutput is the response of listInstanceOrgs.
type InstanceOrgsOutput struct {
	Body struct {
		Orgs []InstanceOrg `json:"orgs" nullable:"false"`
	}
}

func registerInstance(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "listInstanceAuditEvents", Method: http.MethodGet, Path: "/api/v1/instance/audit-events",
		Summary: "List the instance-wide audit log", Tags: []string{"instance"},
		Description: "Instance admins only (browser session; everyone else gets 404). The audit events of every organization " +
			"plus instance-level events (setup, CLI, instance admins), newest first, with the same filters and paging as " +
			"listAuditEvents and an optional org_id. Opening the log (the first page of a query) is audited as " +
			"instance.audit_viewed, in that organization's own log when org_id is set.",
	}, string(authz.InstanceAdmin), true), func(ctx context.Context, in *InstanceAuditEventsInput) (*AuditEventsOutput, error) {
		f, err := h.instanceAuditFilter(ctx, in.InstanceAuditFilterParams)
		if err != nil {
			return nil, err
		}
		out, err := h.auditPage(ctx, f, in.AuditPage)
		if err == nil && in.Cursor == "" {
			h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "instance.audit_viewed",
				Details: auditQueryDetails(f)})
		}
		return out, err
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "exportInstanceAuditEvents", Method: http.MethodGet, Path: "/api/v1/instance/audit-events/export",
		Summary: "Export the instance-wide audit log as CSV", Tags: []string{"instance"},
		Description: "Instance admins only. The same filters as listInstanceAuditEvents, newest first, at most 10,000 rows " +
			"(X-adnek-Truncated: true when cut), with org_id and org_name columns. Audited as instance.audit_exported.",
		Responses: map[string]*huma.Response{"200": {Description: "CSV, one row per event",
			Content: map[string]*huma.MediaType{"text/csv": {Schema: &huma.Schema{Type: "string"}}}}},
	}, string(authz.InstanceAdmin), true), func(ctx context.Context, in *InstanceAuditExportInput) (*AuditExportOutput, error) {
		f, err := h.instanceAuditFilter(ctx, in.InstanceAuditFilterParams)
		if err != nil {
			return nil, err
		}
		name := "instance"
		if f.OrgID != 0 {
			name = itoa(int64(f.OrgID))
		}
		out, err := h.auditExport(ctx, f, name)
		if err == nil {
			d := auditQueryDetails(f)
			d["truncated"] = out.Truncated == "true"
			h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "instance.audit_exported", Details: d})
		}
		return out, err
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "verifyInstanceAuditEvents", Method: http.MethodGet, Path: "/api/v1/instance/audit-events/verify",
		Summary: "Verify the instance-wide audit log", Tags: []string{"instance"},
		Description: "Instance admins only. Walks the hash chain of org_id's audit events, or without it every chain (each " +
			"organization's and the instance-level one), and reports the first break, as verifyAuditEvents.",
	}, string(authz.InstanceAdmin), true), func(ctx context.Context, in *InstanceAuditVerifyInput) (*AuditVerifyOutput, error) {
		if err := h.requireInstance(ctx); err != nil {
			return nil, err
		}
		if h.o.AuditLog == nil {
			return nil, huma.Error503ServiceUnavailable("the audit log is not available")
		}
		ctx = authz.System(ctx) // every org's chain, as the instance-wide log reads them
		orgs := []uint32{in.OrgID}
		if in.OrgID == 0 {
			var err error
			if orgs, err = h.o.AuditLog.AuditChainOrgs(ctx); err != nil {
				slog.ErrorContext(ctx, "list audit chains", "err", err)
				return nil, huma.Error500InternalServerError("could not verify the audit log")
			}
		}
		return h.auditVerify(ctx, orgs)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "listInstanceOrgs", Method: http.MethodGet, Path: "/api/v1/instance/orgs",
		Summary: "List every organization of the instance", Tags: []string{"instance"},
		Description: "Instance admins only. Ids and names, for the instance-wide audit log's filter; no access to the " +
			"organizations' data.",
	}, string(authz.InstanceAdmin), true), func(ctx context.Context, _ *struct{}) (*InstanceOrgsOutput, error) {
		if err := h.requireInstance(ctx); err != nil {
			return nil, err
		}
		if h.o.AuditLog == nil {
			return nil, huma.Error503ServiceUnavailable("the audit log is not available")
		}
		orgs, err := h.o.AuditLog.AuditOrgs(ctx)
		if err != nil {
			slog.ErrorContext(ctx, "list instance orgs", "err", err)
			return nil, huma.Error500InternalServerError("could not list the organizations")
		}
		out := &InstanceOrgsOutput{}
		out.Body.Orgs = make([]InstanceOrg, len(orgs))
		for i, o := range orgs {
			out.Body.Orgs[i] = InstanceOrg{ID: o.ID, Name: o.Name}
		}
		return out, nil
	})
}

// requireInstance lets only instance admins with a browser session through (404 otherwise); denials are audited
// as instance-level authz.denied, so probing the instance surface leaves a trace.
func (h *handlers) requireInstance(ctx context.Context) error {
	p, err := principal(ctx)
	if err != nil {
		return err
	}
	if d := authz.DecideInstance(p); !d.Allowed() {
		h.audit(ctx, audit.Event{Action: "authz.denied", Outcome: audit.Denied,
			Details: map[string]any{"permission": string(authz.InstanceAdmin)}})
		return decisionError(d)
	}
	return nil
}

func (h *handlers) instanceAuditFilter(ctx context.Context, in InstanceAuditFilterParams) (audit.Filter, error) {
	if err := h.requireInstance(ctx); err != nil {
		return audit.Filter{}, err
	}
	f, err := h.auditRange(in.OrgID, in.AuditQuery)
	f.AllOrgs = true
	return f, err
}

// auditQueryDetails records what an instance admin looked at: range and filters, never the rows.
func auditQueryDetails(f audit.Filter) map[string]any {
	d := map[string]any{"from": f.From.UTC(), "to": f.To.UTC()}
	for k, v := range map[string]string{"actor": f.Actor, "action": f.ActionPrefix, "actor_type": f.ActorType,
		"target_type": f.TargetType, "target_id": f.TargetID} {
		if v != "" {
			d[k] = v
		}
	}
	if f.SiteID != 0 {
		d["site_id"] = f.SiteID
	}
	if len(f.Outcomes) > 0 {
		d["outcome"] = f.Outcomes
	}
	return d
}
