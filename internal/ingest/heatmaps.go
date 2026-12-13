package ingest

import (
	"context"
	"fmt"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/adnek-com/adnek/internal/event"
)

// HeatmapWriter stores heatmap events (ClickHouse heatmaps table in production).
type HeatmapWriter interface {
	WriteHeatmaps(ctx context.Context, events []event.Raw) error
}

var heatmapsTotal = promauto.NewCounter(prometheus.CounterOpts{
	Name: "adnek_ingest_heatmaps_total",
	Help: "Heatmap events (one page's batch of clicks, moves and scroll reach) written by the ingest worker.",
})

// StoreHeatmaps makes the worker write heatmap events; without it they are dropped.
func (w *Worker) StoreHeatmaps(hw HeatmapWriter) *Worker {
	w.heatmaps = hw
	return w
}

// splitHeatmaps removes the heatmap events from batch (in place) and returns them apart.
func splitHeatmaps(batch []event.Raw) (rest, heat []event.Raw) {
	rest = batch[:0]
	for _, r := range batch {
		if r.Type == event.TypeHeatmap {
			heat = append(heat, r)
		} else {
			rest = append(rest, r)
		}
	}
	return rest, heat
}

func (w *Worker) writeHeatmaps(ctx context.Context, heat []event.Raw) error {
	if len(heat) == 0 || w.heatmaps == nil {
		return nil
	}
	if err := w.heatmaps.WriteHeatmaps(ctx, heat); err != nil {
		return fmt.Errorf("write %d heatmap events: %w", len(heat), err)
	}
	heatmapsTotal.Add(float64(len(heat)))
	return nil
}
