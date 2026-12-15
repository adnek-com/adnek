// Package clickhouse stores enriched events in ClickHouse.
package clickhouse

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/pressly/goose/v3"

	"github.com/adnek-com/adnek/internal/event"
)

//go:embed migrations/*.sql
var migrations embed.FS

// DB is a native-protocol ClickHouse connection.
type DB struct {
	Conn   driver.Conn
	tenant bool // reads send their organization as custom settings (RowPolicies; set once at start)
}

// Open connects to ClickHouse (clickhouse://user:pass@host:9000/db) and verifies the connection.
func Open(ctx context.Context, url string) (*DB, error) {
	opts, err := ch.ParseDSN(url)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: parse url: %w", err)
	}
	conn, err := ch.Open(opts)
	if err != nil {
		return nil, fmt.Errorf("clickhouse: open: %w", err)
	}
	if err := conn.Ping(ctx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("clickhouse: ping: %w", err)
	}
	return &DB{Conn: conn}, nil
}

// Close closes the connection.
func (db *DB) Close() error { return db.Conn.Close() }

// Ping checks connectivity (readiness).
func (db *DB) Ping(ctx context.Context) error { return db.Conn.Ping(ctx) }

// Migrate applies all pending migrations.
// ClickHouse has no advisory locks: callers serialise this across processes (internal/app takes a Postgres
// advisory lock around it). DDL is idempotent (IF NOT EXISTS); the backfills are not.
func Migrate(ctx context.Context, url string) error { return migrate(ctx, url, 0) }

// migrate applies the migrations up to version (0 = all).
func migrate(ctx context.Context, url string, version int64) error {
	opts, err := ch.ParseDSN(url)
	if err != nil {
		return fmt.Errorf("clickhouse migrate: parse url: %w", err)
	}
	// Backfills (00004 sessions: minutes at 100M events) must not hit the client's default 5-minute read timeout.
	opts.ReadTimeout = max(opts.ReadTimeout, time.Hour)
	sqlDB := ch.OpenDB(opts)
	defer sqlDB.Close()
	fsys, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return fmt.Errorf("clickhouse migrate: %w", err)
	}
	p, err := goose.NewProvider(goose.DialectClickHouse, sqlDB, fsys)
	if err != nil {
		return fmt.Errorf("clickhouse migrate: provider: %w", err)
	}
	if version > 0 {
		_, err = p.UpTo(ctx, version)
	} else {
		_, err = p.Up(ctx)
	}
	if err != nil {
		return fmt.Errorf("clickhouse migrate: up: %w", err)
	}
	return nil
}

// columns is the insert column list; row must return values in exactly this order.
var columns = []string{
	"org_id", "site_id", "ts", "event_id", "session_id", "visitor_id", "user_id",
	"type", "name", "url", "path", "host", "title",
	"referrer", "referrer_host", "channel",
	"utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content", "entry_path",
	"country", "region", "city",
	"device_type", "os", "os_version", "browser", "browser_version", "screen", "language", "ai_agent",
	"value", "duration_ms", "props", "consent",
	"revenue", "revenue_subtotal", "revenue_tax", "revenue_shipping", "revenue_discount", "order_id", "currency",
	"device_model",
	"app_version", "app_build", "platform",
	"original_currency", "original_revenue", "fx_rate",
	"network_type", "sdk",
}

var insertSQL = "INSERT INTO events (" + strings.Join(columns, ", ") + ")"

func row(e *event.Event) []any {
	ec := e.Ecommerce
	if ec == nil {
		ec = &event.Ecommerce{}
	}
	return []any{
		e.OrgID, e.SiteID, e.Timestamp, e.EventID, e.SessionID, e.VisitorID, e.UserID,
		e.Type, e.Name, e.URL, e.Path, e.Host, e.Title,
		e.Referrer, e.ReferrerHost, e.Channel,
		e.UTMSource, e.UTMMedium, e.UTMCampaign, e.UTMTerm, e.UTMContent, e.EntryPath,
		e.Country, e.Region, e.City,
		e.DeviceType, e.OS, e.OSVersion, e.Browser, e.BrowserVersion, e.Screen, e.Language, e.AIAgent,
		e.Value, e.DurationMS, e.Props, e.Consent,
		decimal(ec.Revenue), decimal(ec.Subtotal), decimal(ec.Tax), decimal(ec.Shipping), decimal(ec.Discount), ec.OrderID, ec.Currency,
		e.DeviceModel,
		e.AppVersion, e.AppBuild, e.Platform,
		ec.OriginalCurrency, decimal(ec.OriginalRevenue), ec.FXRate,
		e.NetworkType, e.SDK,
	}
}

// WriteEvents inserts events as one batch (one INSERT, one part per partition). The insert carries a
// deduplication token derived from the event ids, so writing the same set of events again (a retry after an
// ambiguous failure) is dropped by ClickHouse within non_replicated_deduplication_window inserts.
func (db *DB) WriteEvents(ctx context.Context, events []event.Event) error {
	if len(events) == 0 {
		return nil
	}
	ctx = ch.Context(ctx, ch.WithSettings(ch.Settings{
		"insert_deduplication_token": dedupToken(events),
		// Without it a dropped retry still runs visits_mv and double-counts the visit rows (migration 00004).
		"deduplicate_blocks_in_dependent_materialized_views": 1,
	}))
	// Line items first: once the events are stored, a redelivery drops their orders as known (ingest), so items that
	// failed after the events would be lost for good. Items written twice (events failed, batch redelivered) collapse
	// on merge (ecommerce_items key, migration 00005).
	if err := db.writeItems(ctx, events); err != nil {
		return err
	}
	if err := db.writeStacks(ctx, events); err != nil { // samples only: a stack written twice collapses on merge
		return err
	}
	batch, err := db.Conn.PrepareBatch(ctx, insertSQL)
	if err != nil {
		return fmt.Errorf("write events: prepare: %w", err)
	}
	defer batch.Close()
	for i := range events {
		if err := batch.Append(row(&events[i])...); err != nil {
			return fmt.Errorf("write events: append: %w", err)
		}
	}
	if err := batch.Send(); err != nil {
		return fmt.Errorf("write events: send: %w", err)
	}
	return nil
}

// KnownEvents returns which of ids are stored as events of the site in [from, to] (ingest drops redelivered events
// that an earlier delivery wrote). Reads one site's time range of the sorting key.
func (db *DB) KnownEvents(ctx context.Context, orgID, siteID uint32, from, to time.Time, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	known := map[uuid.UUID]bool{}
	if len(ids) == 0 {
		return known, nil
	}
	list := make([]string, len(ids))
	for i, id := range ids {
		list[i] = id.String()
	}
	rows, err := db.Conn.Query(ctx, "SELECT DISTINCT event_id FROM events WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts <= ?"+
		" AND has(arrayMap(x -> toUUID(x), ?), event_id)", orgID, siteID, from.Add(-time.Second), to.Add(time.Second), list) // ts is stored in ms
	if err != nil {
		return nil, fmt.Errorf("known events: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("known events: scan: %w", err)
		}
		known[id] = true
	}
	return known, rows.Err()
}

// dedupToken hashes the sorted event ids: the same set of events gives the same token in any order.
func dedupToken(events []event.Event) string {
	ids := make([]uuid.UUID, len(events))
	for i := range events {
		ids[i] = events[i].EventID
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	h := sha256.New()
	for _, id := range ids {
		h.Write(id[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// writeStacks stores the stack trace samples of the batch's exceptions in app_exception_stacks: one row per org,
// site, fingerprint, app version and release (props.release, else the app version), the latest wins on merge
// (ClickHouse 00011, 00031), with the visitor of that exception (GDPR erasure). Reads use FINAL.
func (db *DB) writeStacks(ctx context.Context, events []event.Event) error {
	var batch driver.Batch
	for i := range events {
		e := &events[i]
		if e.Type != event.TypeException || e.Stack == "" {
			continue
		}
		if batch == nil {
			var err error
			if batch, err = db.Conn.PrepareBatch(ctx, "INSERT INTO app_exception_stacks (org_id, site_id, fingerprint, app_version, release, visitor_id, ts, type, message, stack)"); err != nil {
				return fmt.Errorf("write exception stacks: prepare: %w", err)
			}
			defer batch.Close()
		}
		if err := batch.Append(e.OrgID, e.SiteID, e.Props[event.PropFingerprint], e.AppVersion, cmp.Or(e.Props[event.PropRelease], e.AppVersion), e.VisitorID, e.Timestamp, e.Name,
			e.Props[event.PropMessage], e.Stack); err != nil {
			return fmt.Errorf("write exception stacks: append: %w", err)
		}
	}
	if batch == nil {
		return nil
	}
	if err := batch.Send(); err != nil {
		return fmt.Errorf("write exception stacks: send: %w", err)
	}
	return nil
}
