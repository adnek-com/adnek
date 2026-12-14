package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Calculated metrics (per org) and custom property discovery (per site).

// CalcStore reads and writes an org's calculated metrics. Writes validate; errors are sites.ErrCalcNotFound,
// sites.ErrCalcExists and sites.ErrInvalidCalc.
type CalcStore interface {
	ListCalculatedMetrics(ctx context.Context, orgID uint32) ([]sites.CalculatedMetric, error)
	GetCalculatedMetric(ctx context.Context, orgID uint32, id int64) (sites.CalculatedMetric, error)
	CreateCalculatedMetric(ctx context.Context, m sites.CalculatedMetric) (sites.CalculatedMetric, error)
	UpdateCalculatedMetric(ctx context.Context, m sites.CalculatedMetric) (sites.CalculatedMetric, error)
	DeleteCalculatedMetric(ctx context.Context, orgID uint32, id int64) error
}

// CalcMetric is a calculated metric plus the metric id to query it with.
type CalcMetric struct {
	sites.CalculatedMetric
	Metric string `json:"metric" readOnly:"true" doc:"Metric id for queries: calc:<id>."`
}

// CalcMetricFields are the writable fields of a calculated metric.
type CalcMetricFields struct {
	Name    string `json:"name" minLength:"1" maxLength:"100" doc:"Display name, unique per organization."`
	Op      string `json:"op" enum:"ratio,difference" doc:"ratio: metric_a / metric_b; difference: metric_a - metric_b."`
	MetricA string `json:"metric_a" minLength:"1" maxLength:"200" doc:"Metric id from getCatalog, a goal metric goal:<id>:<kind> or sum:/avg:props.<key>; no calculated metric."`
	MetricB string `json:"metric_b" minLength:"1" maxLength:"200" doc:"Second metric id, as metric_a."`
	Format  string `json:"format" enum:"number,percent,currency" doc:"How values read: number, percent (a ratio is multiplied by 100) or currency (site currency)."`
}

// CalcMetricPatch changes some fields; omitted fields stay.
type CalcMetricPatch struct {
	Name    *string `json:"name,omitempty" minLength:"1" maxLength:"100"`
	Op      *string `json:"op,omitempty" enum:"ratio,difference"`
	MetricA *string `json:"metric_a,omitempty" minLength:"1" maxLength:"200"`
	MetricB *string `json:"metric_b,omitempty" minLength:"1" maxLength:"200"`
	Format  *string `json:"format,omitempty" enum:"number,percent,currency"`
}

// CalcMetricsOutput is the response of listCalculatedMetrics.
type CalcMetricsOutput struct {
	Body struct {
		Metrics []CalcMetric `json:"metrics" nullable:"false"`
	}
}

// CalcMetricOutput is the response of createCalculatedMetric and updateCalculatedMetric.
type CalcMetricOutput struct {
	Body CalcMetric
}

// CalcMetricCreateInput is the request of createCalculatedMetric.
type CalcMetricCreateInput struct {
	ID   uint32 `path:"id" doc:"Organization id"`
	Body CalcMetricFields
}

// CalcMetricInput addresses one calculated metric.
type CalcMetricInput struct {
	ID       uint32 `path:"id" doc:"Organization id"`
	MetricID int64  `path:"metricId" doc:"Calculated metric id"`
}

// CalcMetricPatchInput is the request of updateCalculatedMetric.
type CalcMetricPatchInput struct {
	CalcMetricInput
	Body CalcMetricPatch
}

// EventPropsInput is the request of listEventProps.
type EventPropsInput struct {
	ID    uint32 `path:"id" doc:"The website, app or group (site id)"`
	Event string `query:"event" maxLength:"1024" doc:"Custom event name; empty lists the keys of all pageviews and custom events."`
}

// EventPropsOutput is the response of listEventProps.
type EventPropsOutput struct {
	Body struct {
		Keys []semantic.PropKey `json:"keys" nullable:"false"`
	}
}

const calcDescription = "Calculated metrics are formulas over two catalog metrics (ratio or difference), saved per " +
	"organization and queried as calc:<id> with runQuery like any metric (both operands are computed in the same query, " +
	"so a visit-level operand makes the query visit-level). getCatalog?org_id= and MCP get_catalog list them."

func calcView(m sites.CalculatedMetric) CalcMetric {
	return CalcMetric{CalculatedMetric: m, Metric: m.MetricID()}
}

func registerCalcMetrics(api huma.API, h *handlers) {
	o := h.o
	org := func(ctx context.Context, perm authz.Permission, id uint32) error {
		_, err := h.require(ctx, perm, authz.Org(id))
		if err == nil && o.CalcMetrics == nil {
			err = huma.Error503ServiceUnavailable("calculated metrics are not available")
		}
		return err
	}
	written := func(ctx context.Context, orgID uint32, action string, m sites.CalculatedMetric) {
		h.audit(ctx, audit.Event{OrgID: orgID, Action: action, TargetType: "calculated_metric", TargetID: itoa(m.ID),
			Details: map[string]any{"name": m.Name, "op": m.Op, "metric_a": m.MetricA, "metric_b": m.MetricB}})
		if o.CalcChanged != nil {
			o.CalcChanged(orgID)
		}
	}
	// check rejects operands the semantic layer does not know (goal ids are checked per query).
	check := func(m sites.CalculatedMetric) error {
		for _, id := range []string{m.MetricA, m.MetricB} {
			if !o.Catalog.KnownMetric(id) {
				return huma.Error422UnprocessableEntity("unknown metric " + id + " (see getCatalog; calculated metrics cannot be nested)")
			}
		}
		return nil
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "listCalculatedMetrics", Method: http.MethodGet, Path: "/api/v1/orgs/{id}/calculated-metrics",
		Summary: "List calculated metrics", Description: calcDescription, Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *OrgPathInput) (*CalcMetricsOutput, error) {
		if err := org(ctx, authz.OrgRead, in.ID); err != nil {
			return nil, err
		}
		list, err := o.CalcMetrics.ListCalculatedMetrics(ctx, in.ID)
		if err != nil {
			return nil, calcError(ctx, err)
		}
		out := &CalcMetricsOutput{}
		out.Body.Metrics = make([]CalcMetric, len(list))
		for i, m := range list {
			out.Body.Metrics[i] = calcView(m)
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createCalculatedMetric", Method: http.MethodPost, Path: "/api/v1/orgs/{id}/calculated-metrics",
		DefaultStatus: http.StatusCreated, Summary: "Create a calculated metric", Description: calcDescription, Tags: []string{"query"},
	}, string(authz.GoalsWrite), false), func(ctx context.Context, in *CalcMetricCreateInput) (*CalcMetricOutput, error) {
		if err := org(ctx, authz.GoalsWrite, in.ID); err != nil {
			return nil, err
		}
		b := in.Body
		m := sites.CalculatedMetric{OrgID: in.ID, Name: b.Name, Op: b.Op, MetricA: b.MetricA, MetricB: b.MetricB, Format: b.Format}
		if err := m.Validate(); err != nil {
			return nil, calcError(ctx, err)
		}
		if err := check(m); err != nil {
			return nil, err
		}
		m, err := o.CalcMetrics.CreateCalculatedMetric(ctx, m)
		if err != nil {
			return nil, calcError(ctx, err)
		}
		written(ctx, in.ID, "calculated_metric.created", m)
		return &CalcMetricOutput{Body: calcView(m)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateCalculatedMetric", Method: http.MethodPatch, Path: "/api/v1/orgs/{id}/calculated-metrics/{metricId}",
		Summary: "Change a calculated metric", Description: "Omitted fields stay. " + calcDescription, Tags: []string{"query"},
	}, string(authz.GoalsWrite), false), func(ctx context.Context, in *CalcMetricPatchInput) (*CalcMetricOutput, error) {
		if err := org(ctx, authz.GoalsWrite, in.ID); err != nil {
			return nil, err
		}
		m, err := o.CalcMetrics.GetCalculatedMetric(ctx, in.ID, in.MetricID)
		if err != nil {
			return nil, calcError(ctx, err)
		}
		b := in.Body
		set(&m.Name, b.Name)
		set(&m.Op, b.Op)
		set(&m.MetricA, b.MetricA)
		set(&m.MetricB, b.MetricB)
		set(&m.Format, b.Format)
		if err := m.Validate(); err != nil {
			return nil, calcError(ctx, err)
		}
		if err := check(m); err != nil {
			return nil, err
		}
		if m, err = o.CalcMetrics.UpdateCalculatedMetric(ctx, m); err != nil {
			return nil, calcError(ctx, err)
		}
		written(ctx, in.ID, "calculated_metric.updated", m)
		return &CalcMetricOutput{Body: calcView(m)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteCalculatedMetric", Method: http.MethodDelete, Path: "/api/v1/orgs/{id}/calculated-metrics/{metricId}",
		DefaultStatus: http.StatusNoContent, Summary: "Delete a calculated metric",
		Description: "Saved reports and dashboard widgets that use it show an error until they are changed.", Tags: []string{"query"},
	}, string(authz.GoalsWrite), false), func(ctx context.Context, in *CalcMetricInput) (*struct{}, error) {
		if err := org(ctx, authz.GoalsWrite, in.ID); err != nil {
			return nil, err
		}
		m, err := o.CalcMetrics.GetCalculatedMetric(ctx, in.ID, in.MetricID) // for the audit entry
		if err == nil {
			err = o.CalcMetrics.DeleteCalculatedMetric(ctx, in.ID, in.MetricID)
		}
		if err != nil {
			return nil, calcError(ctx, err)
		}
		written(ctx, in.ID, "calculated_metric.deleted", m)
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "listEventProps", Method: http.MethodGet, Path: "/api/v1/sites/{id}/event-props",
		Summary: "Custom property keys seen on a site",
		Description: "The custom property keys of the site's pageviews and custom events in the last 30 days, most used " +
			"first (top 50); with event, only those of that custom event. Query a key as the dimension props.<key>, or as " +
			"the metrics sum:props.<key> / avg:props.<key> when it carries numbers.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *EventPropsInput) (*EventPropsOutput, error) {
		p, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		if o.PropKeys == nil {
			return nil, huma.Error503ServiceUnavailable("property discovery is not available")
		}
		scope := semantic.Scope{OrgID: s.OrgID, SiteIDs: []uint32{s.ID},
			VisitorLevel: authz.VisitorLevel(p, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled))}
		keys, err := o.PropKeys(ctx, scope, s.ID, in.Event)
		switch {
		case errors.Is(err, semantic.ErrInvalidQuery):
			return nil, huma.Error400BadRequest(err.Error())
		case errors.Is(err, querylimit.ErrBusy):
			return nil, busy(err)
		case err != nil:
			slog.ErrorContext(ctx, "event props", "err", err)
			return nil, huma.Error500InternalServerError("could not list properties")
		}
		out := &EventPropsOutput{}
		out.Body.Keys = keys
		return out, nil
	})
}

// calcError maps store errors to problem responses.
func calcError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, sites.ErrCalcNotFound):
		return huma.Error404NotFound("calculated metric not found")
	case errors.Is(err, sites.ErrCalcExists):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, sites.ErrInvalidCalc):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	slog.ErrorContext(ctx, "calculated metric store", "err", err)
	return huma.Error500InternalServerError("calculated metric operation failed")
}
