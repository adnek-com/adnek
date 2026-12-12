package app

import (
	"log/slog"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

// newVisitLog wires the visits log behind the query limit and the audit pseudonymiser, both keyed by
// ADNEK_SECRET_KEY.
func newVisitLog(cfg config.Config, eng *semantic.Engine, lim *querylimit.Limiter, log *slog.Logger) (api.VisitLog, *audit.IDHasher, error) {
	key, err := cfg.PseudonymKeyBytes() // pseudonyms and visit links outlive key rotations
	if err != nil {
		return nil, nil, err
	}
	if key == nil {
		log.Warn("ADNEK_SECRET_KEY is not set: links to visits and visitors stop working after a restart")
	}
	vl, err := semantic.NewVisitLog(eng, key)
	if err != nil {
		return nil, nil, err
	}
	ids, err := audit.NewIDHasher(key)
	if err != nil {
		return nil, nil, err
	}
	return lim.Visits(vl), ids, nil
}

// newGDPR returns the GDPR tools' reader (docs/privacy-and-compliance.md): the visits log without the query limit (requests
// are rare and must not fail on a busy org), keyed like the visits log so visitor keys resolve.
func newGDPR(cfg config.Config, eng *semantic.Engine) (api.GDPRSource, error) {
	key, err := cfg.PseudonymKeyBytes() // pseudonyms and visit links outlive key rotations
	if err != nil {
		return nil, err
	}
	return semantic.NewVisitLog(eng, key)
}
