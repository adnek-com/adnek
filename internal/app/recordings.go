package app

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/export"
	"github.com/adnek-com/adnek/internal/recordings"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// newRecordings wires the session recording store (docs/tracking/recordings.md): rows in ClickHouse, the data in
// the ADNEK_RECORDINGS_S3_* bucket when one is configured, else in ClickHouse too.
func newRecordings(cfg config.Config, chdb *clickhouse.DB, log *slog.Logger) *recordings.Service {
	s := &recordings.Service{Store: chdb, Log: log,
		Retention:         time.Duration(cfg.RecordingsRetentionDays) * 24 * time.Hour,
		MaxRecordingBytes: uint64(cfg.RecordingsMaxMB) << 20,     //nolint:gosec // G115: validated >= 0
		MaxSiteDayBytes:   uint64(cfg.RecordingsSiteDayMB) << 20, //nolint:gosec // G115: validated >= 0
	}
	if cfg.RecordingsS3Endpoint != "" {
		// The operator's own endpoint (an in-cluster MinIO is fine): no SSRF guard, unlike the per-org data export.
		s.Objects = export.Bucket{Endpoint: cfg.RecordingsS3Endpoint, Region: cfg.RecordingsS3Region,
			Name: cfg.RecordingsS3Bucket, AccessKey: cfg.RecordingsS3AccessKey, Secret: cfg.RecordingsS3SecretKey,
			HTTP: &http.Client{Timeout: 30 * time.Second}}
	}
	return s
}

// recordingEraser deletes the recording objects of visits and sites before ClickHouse deletes their rows (GDPR
// erasure, site deletion by the API and by the retention job's queue); everything else is the ClickHouse DB.
type recordingEraser struct {
	*clickhouse.DB
	rec *recordings.Service
}

func (e recordingEraser) DeleteVisits(ctx context.Context, orgID, siteID uint32, sessionIDs []uint64, visitless []uuid.UUID, visitorIDs []uint64) error {
	if len(sessionIDs) > 0 { // nil would select the whole site; visitless exceptions have no recordings
		if err := e.rec.DeleteObjects(ctx, orgID, siteID, sessionIDs); err != nil {
			return err
		}
	}
	return e.DB.DeleteVisits(ctx, orgID, siteID, sessionIDs, visitless, visitorIDs)
}

func (e recordingEraser) DeleteSiteEvents(ctx context.Context, orgID, siteID uint32) error {
	if err := e.rec.DeleteObjects(ctx, orgID, siteID, nil); err != nil {
		return err
	}
	return e.DB.DeleteSiteEvents(ctx, orgID, siteID)
}
