package app

import (
	"context"
	"log/slog"

	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/ingest"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// hookedWriter stores a batch's event webhook deliveries before the batch is written.
// The worker retries a failed write in place and fails the batch after that, so a failed outbox insert means
// a redelivery, never a lost event; the idempotency keys make the hook's second pass a no-op.
type hookedWriter struct {
	ingest.Writer
	hook *notify.EventHook
}

func (w hookedWriter) WriteEvents(ctx context.Context, events []event.Event) error {
	if err := w.hook.Events(ctx, events); err != nil {
		return err
	}
	return w.Writer.WriteEvents(ctx, events)
}

// withEventHook wraps the worker's writer with the event webhook hook (Postgres webhooks and goals, the site
// registry for site names).
func withEventHook(w ingest.Writer, pg *postgres.DB, reg *sites.Registry, cfg config.Config, log *slog.Logger) ingest.Writer {
	return hookedWriter{Writer: w, hook: &notify.EventHook{Store: pg, Goals: pg, Orgs: pg, Site: reg.Get, BaseURL: cfg.BaseURL,
		MaxPerHour: cfg.WebhookMaxPerHour, Log: log}}
}
