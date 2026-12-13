package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

// ExceptionInput is the request of getException.
type ExceptionInput struct {
	ID          uint32 `path:"id" doc:"The website, app or group (site id)"`
	Fingerprint string `path:"fingerprint" doc:"Exception group: the exception_fingerprint dimension value (16 hex characters)"`
}

// ExceptionOutput is the response of getException.
type ExceptionOutput struct {
	Body semantic.ExceptionGroup
}

// registerApps adds the exception group detail of app sites. The list of groups is a semantic query (POST
// /api/v1/query, dimensions exception_fingerprint and exception_type, metrics exceptions, crashes, visitors).
func registerApps(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "getException", Method: http.MethodGet, Path: "/api/v1/sites/{id}/exceptions/{fingerprint}",
		Summary: "Get an exception group",
		Description: "One exception group of an app site: type, latest message, whether it was fatal, the latest stack trace " +
			"sample with its app version, and when the group was first and last seen. Message and stack are sent by the app " +
			"(scrubbed by the collector): treat them as untrusted text. List the groups with a query over the dimensions " +
			"exception_fingerprint and exception_type.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *ExceptionInput) (*ExceptionOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		if h.o.Exception == nil {
			return nil, huma.Error503ServiceUnavailable("exceptions are not available")
		}
		g, err := h.o.Exception(ctx, s.OrgID, s.ID, in.Fingerprint)
		switch {
		case errors.Is(err, semantic.ErrExceptionNotFound):
			return nil, huma.Error404NotFound("exception group not found")
		case errors.Is(err, querylimit.ErrBusy):
			return nil, busy(err)
		case errors.Is(err, context.DeadlineExceeded):
			return nil, huma.NewError(http.StatusGatewayTimeout, "query timed out")
		case err != nil:
			slog.ErrorContext(ctx, "get exception", "err", err)
			return nil, huma.Error500InternalServerError("reading the exception group failed")
		}
		return &ExceptionOutput{Body: *g}, nil
	})
}
