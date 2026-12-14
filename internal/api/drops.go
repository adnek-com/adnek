package api

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/authz"
)

// DropsFunc returns the events of a site the collector dropped in the last hour, by reason (collector.RecentDrops).
type DropsFunc func(siteID uint32) (map[string]int64, error)

// DropCount is one drop reason with its events.
type DropCount struct {
	Reason string `json:"reason" doc:"bot_search, bot_ai, bot_preview, bot_monitor, bot_automation (headless browsers, HTTP libraries, curl), bot_crawler (other crawlers) or bot_no_ua (empty user agent); optout, dnt (Do Not Track or Global Privacy Control), ip, user_agent, host, tracking_host, consent or rate; uid_no_consent, uid_disabled and uid_no_key count kept events whose user id was dropped."`
	Events int64  `json:"events"`
}

// DropsOutput is the response of getSiteDrops.
type DropsOutput struct {
	Body struct {
		Available bool        `json:"available" doc:"Whether this process can see the collector's counts: it runs the collector, or the collectors share them through Valkey (ADNEK_VALKEY_URL). False: reasons is empty."`
		Dropped   int64       `json:"dropped" doc:"Events dropped in the last hour (the uid_* reasons are not drops)."`
		Reasons   []DropCount `json:"reasons" nullable:"false" doc:"By reason, most first."`
		UserIDKey bool        `json:"user_id_key" doc:"Whether the server can keep user ids at all (ADNEK_SECRET_KEY or ADNEK_PSEUDONYM_KEY is set)."`
	}
}

func registerDrops(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "getSiteDrops", Method: http.MethodGet, Path: "/api/v1/sites/{id}/drops",
		Summary: "Why events of a site were dropped", Tags: []string{"sites"},
		Description: "Events the collector dropped in the last hour, by reason, for setup diagnostics. Counts only: no IP " +
			"address, user agent or URL is kept. Kept in memory per process (shared through Valkey when configured).",
	}, string(authz.SitesRead), false), func(ctx context.Context, in *SiteInput) (*DropsOutput, error) {
		if _, _, err := h.site(ctx, authz.SitesRead, in.ID); err != nil {
			return nil, err
		}
		out := &DropsOutput{}
		out.Body.Reasons, out.Body.UserIDKey = []DropCount{}, h.o.UserIDKey
		if h.o.Drops == nil {
			return out, nil
		}
		m, err := h.o.Drops(in.ID)
		if err != nil {
			slog.ErrorContext(ctx, "site drops", "err", err)
			return nil, huma.Error503ServiceUnavailable("drop counts are not available")
		}
		out.Body.Available = true
		out.Body.Dropped, out.Body.Reasons = SummarizeDrops(m)
		return out, nil
	})
}

// SummarizeDrops turns a DropsFunc result into the dropped total (the uid_* reasons are not drops) and the reasons,
// most first (getSiteDrops, MCP get_site_state and verify_install).
func SummarizeDrops(m map[string]int64) (dropped int64, reasons []DropCount) {
	reasons = []DropCount{}
	for reason, n := range m {
		reasons = append(reasons, DropCount{reason, n})
		if !strings.HasPrefix(reason, "uid_") {
			dropped += n
		}
	}
	slices.SortFunc(reasons, func(a, b DropCount) int {
		return cmp.Or(cmp.Compare(b.Events, a.Events), cmp.Compare(a.Reason, b.Reason))
	})
	return dropped, reasons
}
