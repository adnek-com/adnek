package app

import (
	"log/slog"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/egress"
	"github.com/adnek-com/adnek/internal/export"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// newExportService is the data export's settings side (api role) and the job's base: the bucket secret sealed with
// ADNEK_SECRET_KEY; without the key the export is unavailable (its endpoints answer 503, the job idles).
func newExportService(cfg config.Config, pg *postgres.DB) (*export.Service, error) {
	s := &export.Service{Store: pg, AllowPrivate: cfg.ExportPrivateEndpoints}
	for _, h := range cfg.ExportAllowedEndpoints {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			s.PrivateHosts = append(s.PrivateHosts, h)
		}
	}
	key, err := cfg.Key()
	if err != nil || key == nil {
		return s, err
	}
	prev, err := cfg.PreviousKey()
	if err != nil {
		return nil, err
	}
	s.Sealer, err = iam.NewSealer(key, prev)
	return s, err
}

// exportReadTimeout bounds one ClickHouse read of the export job (a page of events or a day of visits).
const exportReadTimeout = 10 * time.Minute

// newExportJob wires the daily data export of the worker role: raw rows through the semantic layer over the main
// ClickHouse user, uploads through the SSRF guard (private addresses only for hosts in ADNEK_EXPORT_ALLOWED_ENDPOINTS;
// loopback, link-local and cloud metadata stay blocked).
func newExportJob(cfg config.Config, pg *postgres.DB, ch *clickhouse.DB, reg *sites.Registry, log *slog.Logger) (*export.Job, error) {
	svc, err := newExportService(cfg, pg)
	if err != nil {
		return nil, err
	}
	eng := semantic.NewEngine(ch.Conn, semantic.DefaultCatalog().WithSessionTimeout(cfg.SessionTimeout), exportReadTimeout)
	eng.UseNetwork(reg) // own_websites channel, as in reports
	if cfg.ExportPrivateEndpoints {
		log.Warn("ADNEK_EXPORT_PRIVATE_ENDPOINTS is deprecated: it lets every org admin export to any private address; list the hosts in ADNEK_EXPORT_ALLOWED_ENDPOINTS")
	}
	return &export.Job{Svc: svc, Data: eng, HTTP: egress.NewClient(5*time.Minute, egress.PublicIP, nil),
		PrivateHTTP: egress.NewClient(5*time.Minute, egress.InternalIP, nil), Log: log}, nil
}
