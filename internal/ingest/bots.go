package ingest

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/adnek-com/adnek/internal/event"
)

// BotWriter persists bot hits (ClickHouse bot_hits).
type BotWriter interface {
	WriteBotHits(ctx context.Context, rows []event.BotRow) error
}

// StoreBots makes the worker write bot hits (event.TypeBotHit, docs/tracking/bots-and-ai.md) to bw; without it they are
// dropped. They are never sessionised nor written to events.
func (w *Worker) StoreBots(bw BotWriter) *Worker {
	w.bots = bw
	return w
}

// splitBots moves the bot hits out of batch (in place) and returns them as bot_hits rows.
func splitBots(batch []event.Raw) ([]event.Raw, []event.BotRow) {
	kept := batch[:0]
	var rows []event.BotRow
	for _, r := range batch {
		if r.Type != event.TypeBotHit {
			kept = append(kept, r)
			continue
		}
		if r.Bot == nil {
			continue
		}
		row := event.BotRow{OrgID: r.OrgID, SiteID: r.SiteID, Timestamp: r.Timestamp, HitID: r.EventID,
			Bot: r.Bot.Name, Category: r.Bot.Category, Status: r.Bot.Status, Source: r.Bot.Source, Path: "/"}
		if u, err := url.Parse(r.URL); err == nil {
			row.Host = strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
			if u.Path != "" {
				row.Path = u.Path
			}
		}
		rows = append(rows, row)
	}
	return kept, rows
}

// writeBots writes the batch's bot hits. A redelivered batch writes them again: bot_hits collapses rows with the same
// hit id on merge, and reports read it with FINAL.
func (w *Worker) writeBots(ctx context.Context, rows []event.BotRow) error {
	if w.bots == nil || len(rows) == 0 {
		return nil
	}
	if err := w.bots.WriteBotHits(ctx, rows); err != nil {
		return fmt.Errorf("write %d bot hits: %w", len(rows), err)
	}
	return nil
}
