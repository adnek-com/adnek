// Package postgres stores adnek's metadata (orgs, sites, goals, API tokens, daily salts) in PostgreSQL.
package postgres

//go:generate go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.30.0 generate -f ../../../sqlc.yaml

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib" // database/sql for goose
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

//go:embed migrations/*.sql
var migrations embed.FS

// rolesSQL sets up the row-level security roles; Migrate runs it before and after the migrations (roles.sql).
//
//go:embed roles.sql
var rolesSQL string

// ErrNotFound is returned when a requested row (or a referenced org) does not exist.
var ErrNotFound = errors.New("not found")

const (
	tokenPrefix   = "adk_"
	tokenBytes    = 32
	tokenLen      = len(tokenPrefix) + 43 // base64url without padding of 32 bytes
	saltBytes     = 32
	saltRetention = 2 // days of salts kept before the requested day
)

// DB is a PostgreSQL connection pool with adnek's metadata queries.
type DB struct {
	Pool *pgxpool.Pool
	q    *pgdb.Queries
}

// Org is a tenant.
type Org struct {
	ID        uint32
	Name      string
	CreatedAt time.Time
}

// Token is an API token's metadata; the plaintext is never stored.
type Token struct {
	ID        int64
	OrgID     uint32
	Name      string
	Scopes    []string
	ExpiresAt *time.Time
}

// Open connects to PostgreSQL and verifies the connection.
func Open(ctx context.Context, url string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse url: %w", err) // pgx redacts the password
	}
	cfg.PrepareConn = scopeConn
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: ping: %w", err)
	}
	return &DB{Pool: pool, q: pgdb.New(pool)}, nil
}

// Close closes the pool.
func (db *DB) Close() { db.Pool.Close() }

// Ping checks connectivity (readiness).
func (db *DB) Ping(ctx context.Context) error { return db.Pool.Ping(ctx) }

// migrateLockKey is the Postgres advisory lock key of Migrate ("adnekpgm").
const migrateLockKey int64 = 0x61646e656b70676d

// Migrate applies all pending migrations. A Postgres advisory session lock serialises concurrent callers (pods)
// over the whole run, roles.sql included: its GRANT ... ON ALL TABLES rewrites pg_class rows without a table lock, so
// next to another caller's ALTER TABLE one of them fails with "tuple concurrently updated".
// Migrations see every org (adnek.org_id '*', migration 00044), so a data migration on a tenant table is not
// emptied by row-level security when the migrating user is not a superuser. The row-level security roles are set up
// before and after (roles.sql): before, so the migrations find them usable; after, for the tables and functions the
// migrations created, and for roles an operator added after the first install.
func Migrate(ctx context.Context, url string) error {
	return WithAdvisoryLock(ctx, url, migrateLockKey, func(ctx context.Context) error { return migrate(ctx, url) })
}

func migrate(ctx context.Context, url string) error {
	cc, err := pgx.ParseConfig(url)
	if err != nil {
		return fmt.Errorf("postgres migrate: parse url: %w", err)
	}
	cc.RuntimeParams[tenantSetting] = "*"
	sqlDB := stdlib.OpenDB(*cc)
	defer sqlDB.Close()
	fsys, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return fmt.Errorf("postgres migrate: %w", err)
	}
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fmt.Errorf("postgres migrate: locker: %w", err)
	}
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, fsys, goose.WithSessionLocker(locker))
	if err != nil {
		return fmt.Errorf("postgres migrate: provider: %w", err)
	}
	if err := setupRoles(ctx, sqlDB); err != nil {
		return err
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("postgres migrate: up: %w", err)
	}
	return setupRoles(ctx, sqlDB)
}

// setupRoles runs roles.sql. Roles and their memberships are shared by every database of the cluster, but advisory
// locks are per database, so the migration of another database can create or grant the same role at once: Postgres
// then aborts with "tuple concurrently updated" or a duplicate role. Those are retried; the script is idempotent and
// one transaction, so the next try finds the other's roles and skips them.
// ponytail: retry, not a cluster-wide lock (an advisory lock in the postgres database needs CONNECT there, which
// managed services may not grant); the roles are created once per cluster, so only first installs race.
func setupRoles(ctx context.Context, db *sql.DB) error {
	var err error
	for i := range 6 {
		if _, err = db.ExecContext(ctx, rolesSQL); err == nil {
			return nil
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || !slices.Contains([]string{"XX000", "23505", "42710", "40001", "40P01"}, pgErr.Code) {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(i+1) * 100 * time.Millisecond):
		}
	}
	return fmt.Errorf("postgres migrate: roles: %w", err)
}

// WithAdvisoryLock runs fn while it holds the session-level advisory lock key on its own connection, waiting
// for another holder first. Used to serialise the ClickHouse migrations (which have no lock of their own)
// across processes. Closing the connection releases the lock, also when fn panics or the process dies.
func WithAdvisoryLock(ctx context.Context, url string, key int64, fn func(context.Context) error) error {
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return fmt.Errorf("advisory lock: connect: %w", err)
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", key); err != nil {
		return fmt.Errorf("advisory lock: %w", err)
	}
	return fn(ctx)
}

// CreateOrg creates a tenant.
func (db *DB) CreateOrg(ctx context.Context, name string) (Org, error) {
	r, err := db.q.CreateOrg(ctx, name)
	if err != nil {
		return Org{}, fmt.Errorf("create org: %w", err)
	}
	return Org{ID: uint32(r.ID), Name: r.Name, CreatedAt: r.CreatedAt}, nil
}

// CreateSite creates a site in org orgID. Empty timezone means UTC, empty currency EUR.
// Returns ErrNotFound if the org does not exist.
func (db *DB) CreateSite(ctx context.Context, orgID uint32, name, domain, timezone, currency string) (sites.Site, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return sites.Site{}, err
	}
	if timezone == "" {
		timezone = "UTC"
	}
	if _, err := time.LoadLocation(timezone); err != nil {
		return sites.Site{}, fmt.Errorf("create site: invalid timezone %q: %w", timezone, err)
	}
	if currency == "" {
		currency = "EUR"
	}
	if !sites.ValidCurrency(currency) {
		return sites.Site{}, fmt.Errorf("create site: invalid currency %q (ISO 4217 code, e.g. EUR)", currency)
	}
	def := sites.Site{}
	_ = def.ApplyPreset("")
	r, err := db.q.CreateSite(ctx, pgdb.CreateSiteParams{OrgID: oid, Name: name, Domain: domain, Timezone: timezone, Currency: currency,
		Kind: def.Kind, Features: def.FeatureList()})
	if err != nil {
		return sites.Site{}, fmt.Errorf("create site: %w", mapErr(err))
	}
	return site(r.ID, r.OrgID, r.Name, r.Domain, r.Timezone, r.Currency, r.VisitorLogEnabled, r.TrackingHost, r.TrackingHostStrict, r.Kind, r.Features, r.CrossSite, r.AllSites, r.HeatmapSample), nil
}

// ListSites returns all sites of all orgs (for the in-memory site registry).
func (db *DB) ListSites(ctx context.Context) ([]sites.Site, error) {
	rows, err := db.q.ListSites(ctx)
	if err != nil {
		return nil, fmt.Errorf("list sites: %w", err)
	}
	out := make([]sites.Site, len(rows))
	for i, r := range rows {
		out[i] = site(r.ID, r.OrgID, r.Name, r.Domain, r.Timezone, r.Currency, r.VisitorLogEnabled, r.TrackingHost, r.TrackingHostStrict, r.Kind, r.Features, r.CrossSite, r.AllSites, r.HeatmapSample)
	}
	return out, nil
}

// ListSitesByOrg returns the sites of one org.
func (db *DB) ListSitesByOrg(ctx context.Context, orgID uint32) ([]sites.Site, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListSitesByOrg(ctx, oid)
	if err != nil {
		return nil, fmt.Errorf("list sites by org: %w", err)
	}
	out := make([]sites.Site, len(rows))
	for i, r := range rows {
		out[i] = site(r.ID, r.OrgID, r.Name, r.Domain, r.Timezone, r.Currency, r.VisitorLogEnabled, r.TrackingHost, r.TrackingHostStrict, r.Kind, r.Features, r.CrossSite, r.AllSites, r.HeatmapSample)
	}
	return out, nil
}

// SitesByIDs returns the sites with the given ids (unknown ids are left out), with their orgs.
func (db *DB) SitesByIDs(ctx context.Context, ids []uint32) ([]sites.Site, error) {
	in := make([]int32, 0, len(ids))
	for _, id := range ids {
		if oid, err := dbID(id); err == nil {
			in = append(in, oid)
		}
	}
	rows, err := db.q.SitesByIDs(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("sites by ids: %w", err)
	}
	out := make([]sites.Site, len(rows))
	for i, r := range rows {
		out[i] = site(r.ID, r.OrgID, r.Name, r.Domain, r.Timezone, r.Currency, r.VisitorLogEnabled, r.TrackingHost, r.TrackingHostStrict, r.Kind, r.Features, r.CrossSite, r.AllSites, r.HeatmapSample)
	}
	return out, nil
}

// OrgName returns the name of org orgID, or ErrNotFound.
func (db *DB) OrgName(ctx context.Context, orgID uint32) (string, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return "", err
	}
	r, err := db.q.GetOrg(ctx, oid)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("get org: %w", err)
	}
	return r.Name, nil
}

// DailySalt returns the 32-byte salt for the UTC date of day, creating it on first use.
// Concurrent callers (any number of collectors) always get the same salt. Salts older than
// two days before day are deleted, which makes old visitor hashes unlinkable.
func (db *DB) DailySalt(ctx context.Context, day time.Time) ([]byte, error) {
	d := utcDate(day)
	salt := make([]byte, saltBytes)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("daily salt: random: %w", err)
	}
	if err := db.q.InsertDailySalt(ctx, pgdb.InsertDailySaltParams{Day: d, Salt: salt}); err != nil {
		return nil, fmt.Errorf("daily salt: insert: %w", err)
	}
	// Re-read: if another caller won the insert race, its salt is the one that counts.
	salt, err := db.q.GetDailySalt(ctx, d)
	if err != nil {
		return nil, fmt.Errorf("daily salt: get: %w", err)
	}
	if err := db.q.DeleteDailySaltsBefore(ctx, d.AddDate(0, 0, -saltRetention)); err != nil {
		return nil, fmt.Errorf("daily salt: delete old: %w", err)
	}
	return salt, nil
}

// CreateAPIToken creates a token for org orgID and returns its plaintext exactly once.
// Only the SHA-256 hash is stored. Returns ErrNotFound if the org does not exist.
func (db *DB) CreateAPIToken(ctx context.Context, orgID uint32, name string, scopes []string) (string, Token, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return "", Token{}, err
	}
	plaintext, hash, err := newToken()
	if err != nil {
		return "", Token{}, err
	}
	if scopes == nil {
		scopes = []string{} // column is NOT NULL
	}
	r, err := db.q.CreateAPIToken(ctx, pgdb.CreateAPITokenParams{OrgID: oid, Name: name, TokenHash: hash, Scopes: scopes})
	if err != nil {
		return "", Token{}, fmt.Errorf("create api token: %w", mapErr(err))
	}
	return plaintext, Token{ID: r.ID, OrgID: uint32(r.OrgID), Name: r.Name, Scopes: r.Scopes, ExpiresAt: r.ExpiresAt}, nil
}

// LookupAPIToken resolves a plaintext token. Returns ErrNotFound if it is malformed, unknown or expired.
func (db *DB) LookupAPIToken(ctx context.Context, plaintext string) (Token, error) {
	if len(plaintext) != tokenLen || !strings.HasPrefix(plaintext, tokenPrefix) {
		return Token{}, ErrNotFound // skip the DB round trip for garbage
	}
	r, err := db.q.LookupAPIToken(ctx, hashToken(plaintext))
	if errors.Is(err, pgx.ErrNoRows) {
		return Token{}, ErrNotFound
	}
	if err != nil {
		return Token{}, fmt.Errorf("lookup api token: %w", err)
	}
	return Token{ID: r.ID, OrgID: uint32(r.OrgID), Name: r.Name, Scopes: r.Scopes, ExpiresAt: r.ExpiresAt}, nil
}

func newToken() (plaintext, hash string, err error) {
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("token: random: %w", err)
	}
	plaintext = tokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	return plaintext, hashToken(plaintext), nil
}

func hashToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

func utcDate(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// dbID converts an external id to the Postgres integer type, rejecting values that would wrap.
func dbID(id uint32) (int32, error) {
	if id > math.MaxInt32 {
		return 0, fmt.Errorf("id %d: %w", id, ErrNotFound)
	}
	return int32(id), nil
}

// site maps a row to sites.Site. Identity columns are always positive, so the conversion is lossless. The features
// column only holds known ids (CHECK constraint), so SetFeatures cannot fail here.
func site(id, orgID int32, name, domain, tz, currency string, visitorLog bool, trackingHost string, strict bool, kind string, features []string,
	crossSite, all bool, heatmapSample int16) sites.Site {
	s := sites.Site{ID: uint32(id), OrgID: uint32(orgID), Name: name, Domain: domain, Timezone: tz, Currency: currency,
		VisitorLogEnabled: visitorLog, TrackingHost: trackingHost, TrackingHostStrict: strict, Kind: kind,
		CrossSite: crossSite && kind != sites.KindGroup, All: all, HeatmapSample: int(heatmapSample)}
	_ = s.SetFeatures(features)
	return s
}

// mapErr turns a foreign key violation (unknown org) into ErrNotFound.
func mapErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return errors.Join(ErrNotFound, err)
	}
	return err
}
