package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/egress"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mail"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// newNotifier wires alerts, scheduled reports and notification channels (internal/notify) for the api role:
// queries through the per-org query limit, email through the identity's sender, webhooks through the SSRF guard,
// channel URLs and secrets sealed with ADNEK_SECRET_KEY (channels are off without it), site activity (first and
// latest event, for tracking_stopped and unusual alerts) cached for a minute.
func newNotifier(cfg config.Config, pg *postgres.DB, runner notify.Runner, activity func(context.Context, uint32) (map[uint32]sites.Activity, error),
	cat *semantic.Catalog, sender mail.Sender, log *slog.Logger,
) (*notify.Service, error) {
	s := &notify.Service{
		Store: pg, Events: pg, Sites: pg, Groups: pg, Users: pg, Goals: pg, Orgs: pg, Runner: runner, Catalog: cat, Mail: sender,
		Activity: sites.NewActivityCache(activity, time.Minute).Activity, // tracking_stopped, unusual baselines
		HTTP:     egress.NewClient(10*time.Second, egress.PublicIP, nil),
		BaseURL:  cfg.BaseURL, Log: log, WebhookMaxPerHour: cfg.WebhookMaxPerHour,
	}
	key, err := cfg.Key()
	if err != nil {
		return nil, err
	}
	if key != nil {
		prev, err := cfg.PreviousKey()
		if err != nil {
			return nil, err
		}
		if s.Sealer, err = iam.NewSealer(key, prev); err != nil {
			return nil, err
		}
	} // else off, logged once by warnWithoutSecretKey
	if !mail.Enabled(sender) {
		log.Info("alert and report emails are not sent: SMTP is not configured (ADNEK_SMTP_URL)")
	}
	return s, nil
}
