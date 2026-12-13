package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// FXRates returns every stored exchange rate by day and currency (migration 00082, internal/fx).
// ponytail: loads the whole table (about 11,000 rows a year); filter by day once that matters.
func (db *DB) FXRates(ctx context.Context) (map[time.Time]map[string]float64, error) {
	rows, err := db.Pool.Query(ctx, "SELECT day, currency, rate FROM fx_rates")
	if err != nil {
		return nil, fmt.Errorf("fx rates: %w", err)
	}
	defer rows.Close()
	out := map[time.Time]map[string]float64{}
	for rows.Next() {
		var (
			day  time.Time
			cur  string
			rate float64
		)
		if err := rows.Scan(&day, &cur, &rate); err != nil {
			return nil, fmt.Errorf("fx rates: scan: %w", err)
		}
		day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
		if out[day] == nil {
			out[day] = map[string]float64{}
		}
		out[day][cur] = rate
	}
	return out, rows.Err()
}

// SaveFXRates stores rates by day and currency; a stored day and currency is overwritten.
func (db *DB) SaveFXRates(ctx context.Context, days map[time.Time]map[string]float64) error {
	b := &pgx.Batch{}
	for day, rates := range days {
		for cur, rate := range rates {
			b.Queue("INSERT INTO fx_rates (day, currency, rate) VALUES ($1, $2, $3) ON CONFLICT (day, currency) DO UPDATE SET rate = EXCLUDED.rate",
				day.UTC(), cur, rate)
		}
	}
	if err := db.Pool.SendBatch(ctx, b).Close(); err != nil {
		return fmt.Errorf("save fx rates: %w", err)
	}
	return nil
}
