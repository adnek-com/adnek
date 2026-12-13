package app

import (
	"log/slog"
	"time"

	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/egress"
	"github.com/adnek-com/adnek/internal/fx"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// newFXJob returns the exchange rate job of the worker role: the ingest worker converts with its Rates, the job
// downloads the ECB daily file through the outbound guard (ADNEK_FX_RATES_URL, "off" = embedded rates only).
func newFXJob(cfg config.Config, pg *postgres.DB, log *slog.Logger) *fx.Job {
	url := cfg.FXRatesURL
	if url == "off" {
		url = ""
	}
	return &fx.Job{Store: pg, HTTP: egress.NewClient(30*time.Second, egress.PublicIP, nil), URL: url, Rates: fx.NewRates(), Log: log}
}
