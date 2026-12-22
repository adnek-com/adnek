// Package config loads adnek's runtime configuration from environment variables.
// adnek never writes configuration to disk (12-factor): env / ConfigMap / Secret only.
package config

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
)

// Roles a process can run. "all" enables every role (small/single-node mode).
const (
	RoleAll       = "all"
	RoleCollector = "collector"
	RoleWorker    = "worker"
	RoleAPI       = "api"
	RoleMCP       = "mcp"
	RoleWeb       = "web"
)

var knownRoles = []string{RoleAll, RoleCollector, RoleWorker, RoleAPI, RoleMCP, RoleWeb}

// Config is the complete runtime configuration.
type Config struct {
	Roles    []string `env:"ADNEK_ROLES" envDefault:"all" envSeparator:","`
	HTTPAddr string   `env:"ADNEK_HTTP_ADDR" envDefault:":8080"`
	// MetricsAddr serves GET /metrics and /internal/tls-allowed on their own port, unauthenticated, so it is never
	// routed publicly. Loopback by default; containers set ":9090" so Prometheus or Caddy can reach it. Empty disables it.
	MetricsAddr string `env:"ADNEK_METRICS_ADDR" envDefault:"127.0.0.1:9090"`
	BaseURL     string `env:"ADNEK_BASE_URL" envDefault:"http://localhost:8080"`

	LogLevel  string `env:"ADNEK_LOG_LEVEL" envDefault:"info"`  // debug|info|warn|error
	LogFormat string `env:"ADNEK_LOG_FORMAT" envDefault:"json"` // json|text

	// Required for the roles that use them (Validate); no built-in credentials.
	PostgresURL   string `env:"ADNEK_POSTGRES_URL"`
	ClickHouseURL string `env:"ADNEK_CLICKHOUSE_URL"`
	// ClickHouseReadURL is a read-only ClickHouse user for analytics queries (REST, MCP, reports); empty: ClickHouseURL.
	ClickHouseReadURL string `env:"ADNEK_CLICKHOUSE_READ_URL"`
	// ClickHouseRequireRowPolicies fails the start of the api and mcp roles unless the read user's row policies are in
	// place (docs/configuration.md "Row policies"); false: a warning, and isolation rests on adnek's own filters.
	ClickHouseRequireRowPolicies bool `env:"ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES" envDefault:"false"`

	// NATSURL empty => embedded NATS server (only valid when collector and worker run in the same process).
	NATSURL      string `env:"ADNEK_NATS_URL"`
	NATSDataDir  string `env:"ADNEK_NATS_DATA_DIR" envDefault:"./data/nats"`
	NATSReplicas int    `env:"ADNEK_NATS_REPLICAS" envDefault:"1"`
	// QueueMaxBytes caps the event stream (0: 10 GiB, embedded NATS: half the free disk space up to 10 GiB).
	QueueMaxBytes int64 `env:"ADNEK_QUEUE_MAX_BYTES" envDefault:"0"`

	// ValkeyURL empty => in-memory session store (only valid with a single worker process).
	ValkeyURL string `env:"ADNEK_VALKEY_URL"`

	// GeoIPPath points to an MMDB file (DB-IP Lite or MaxMind). Empty => geo enrichment disabled.
	GeoIPPath string `env:"ADNEK_GEOIP_PATH"`
	// GeoIPURL set: the worker downloads the database from it into GeoIPPath in the background (it runs without geo
	// until then) and fetches the next month's file once that one is 32 days old (enrich.KeepGeoIP). {month} = YYYY-MM.
	// Ignored without GeoIPPath.
	GeoIPURL string `env:"ADNEK_GEOIP_URL"`

	// FXRatesURL is the ECB daily reference rate file the worker downloads to convert amounts in other currencies
	// (internal/fx). "off" => no download: the rates embedded in the binary (90 days up to its release) are used.
	FXRatesURL string `env:"ADNEK_FX_RATES_URL" envDefault:"https://www.ecb.europa.eu/stats/eurofxref/eurofxref-daily.xml"`

	// TrustedProxies are CIDRs whose X-Forwarded-For (and X-Forwarded-Host) header is trusted.
	TrustedProxies []netip.Prefix `env:"ADNEK_TRUSTED_PROXIES" envSeparator:","`

	// Host separation (docs/tracking/multi-domain.md). AdminHosts serve the full surface besides the host of BaseURL; the
	// tracking hosts of the sites serve only the collector paths. StrictHosts: other hosts get 404.
	AdminHosts  []string `env:"ADNEK_ADMIN_HOSTS" envSeparator:","`
	StrictHosts bool     `env:"ADNEK_STRICT_HOSTS" envDefault:"false"`
	// PublicIPs are the addresses tracking-host DNS records must point at (shown in Settings, checked by the
	// tracking host check). Empty: the UI explains how to find them.
	PublicIPs []netip.Addr `env:"ADNEK_PUBLIC_IPS" envSeparator:","`

	SessionTimeout      time.Duration `env:"ADNEK_SESSION_TIMEOUT" envDefault:"30m"`
	IngestBatchSize     int           `env:"ADNEK_INGEST_BATCH_SIZE" envDefault:"5000"`
	IngestFlushInterval time.Duration `env:"ADNEK_INGEST_FLUSH_INTERVAL" envDefault:"1s"`
	QueryTimeout        time.Duration `env:"ADNEK_QUERY_TIMEOUT" envDefault:"30s"`
	// MCPQueryTimeout and MCPMaxBytesPerQuery bound each ClickHouse query of an MCP tool call (semantic.WithQueryLimits):
	// max_execution_time (never above ADNEK_QUERY_TIMEOUT) and max_bytes_to_read (uncompressed); 0 = no bound of its own.
	MCPQueryTimeout     time.Duration `env:"ADNEK_MCP_QUERY_TIMEOUT" envDefault:"20s"`
	MCPMaxBytesPerQuery int64         `env:"ADNEK_MCP_MAX_BYTES_PER_QUERY" envDefault:"10737418240"`
	SiteRefreshInterval time.Duration `env:"ADNEK_SITE_REFRESH_INTERVAL" envDefault:"30s"`
	MigrateOnStart      bool          `env:"ADNEK_MIGRATE_ON_START" envDefault:"true"`
	ShutdownTimeout     time.Duration `env:"ADNEK_SHUTDOWN_TIMEOUT" envDefault:"20s"`

	// Abuse limits (docs/configuration.md). HTTPReadTimeout bounds reading request headers and body on the main port.
	HTTPReadTimeout time.Duration `env:"ADNEK_HTTP_READ_TIMEOUT" envDefault:"15s"`
	// SessionMaxBytes is the heap budget of the in-memory session store; 0 (unset): 25 % of the container memory
	// limit, 256 MiB without one (app.tuneMemory).
	SessionMaxBytes int `env:"ADNEK_SESSION_MAX_BYTES"`
	// CollectorRate/Burst: per client address (IPv4 address, IPv6 /64) token bucket of tracked events; rate 0 disables.
	CollectorRate  float64 `env:"ADNEK_COLLECTOR_RATE" envDefault:"50"`
	CollectorBurst int     `env:"ADNEK_COLLECTOR_BURST" envDefault:"200"`
	// IngestRate/Burst: token bucket of events per ingest token (POST /api/v1/ingest/events with a service token),
	// instead of the per-address limit; rate 0 disables.
	IngestRate  float64 `env:"ADNEK_INGEST_RATE" envDefault:"200"`
	IngestBurst int     `env:"ADNEK_INGEST_BURST" envDefault:"2000"`
	// ExceptionRate/Burst: token bucket of exception events per site, before they reach the queue (drop reason
	// exception_rate); rate 0 disables.
	ExceptionRate  float64 `env:"ADNEK_EXCEPTION_RATE" envDefault:"50"`
	ExceptionBurst int     `env:"ADNEK_EXCEPTION_BURST" envDefault:"500"`
	// QueryConcurrencyPerOrg caps the analytics queries one org runs at once (REST, MCP, realtime); 0 disables.
	QueryConcurrencyPerOrg int `env:"ADNEK_QUERY_CONCURRENCY_PER_ORG" envDefault:"4"`
	// QueryConcurrencyTotal caps the analytics queries of all orgs together in this process; 0 disables.
	QueryConcurrencyTotal int `env:"ADNEK_QUERY_CONCURRENCY_TOTAL" envDefault:"32"`
	// WebhookMaxPerHour caps the deliveries of one event webhook in any hour (goal and order events come from
	// browsers, so anybody can trigger them); events over it are dropped and logged. 0 disables.
	WebhookMaxPerHour int `env:"ADNEK_WEBHOOK_MAX_PER_HOUR" envDefault:"500"`

	// IAM. SecretKey is the 32-byte key-encryption key, base64 (ADNEK_SECRET_KEY, or the file in
	// ADNEK_SECRET_KEY_FILE). TOTP and passkeys need it; without it password login still works.
	SecretKey     string `env:"ADNEK_SECRET_KEY"`
	SecretKeyFile string `env:"ADNEK_SECRET_KEY_FILE,file"`
	// Key rotation (docs/configuration.md "Rotating the secret key"): the previous key still opens secrets sealed with it until `adnek secrets
	// rotate` has re-sealed them. PseudonymKey keys user-id pseudonyms, audit id hashes and visit links; it defaults
	// to ADNEK_SECRET_KEY, so pin it to the old key before rotating or historical pseudonyms stop matching.
	SecretKeyPrevious     string `env:"ADNEK_SECRET_KEY_PREVIOUS"`
	SecretKeyPreviousFile string `env:"ADNEK_SECRET_KEY_PREVIOUS_FILE,file"`
	// SecretKeyPreviousUntil overrides the rotation time of embed tokens: tokens of the previous key issued before it verify
	// (default: when a server first ran with the current key). RFC 3339.
	SecretKeyPreviousUntil time.Time `env:"ADNEK_SECRET_KEY_PREVIOUS_UNTIL"`
	PseudonymKey           string    `env:"ADNEK_PSEUDONYM_KEY"`
	PseudonymKeyFile       string    `env:"ADNEK_PSEUDONYM_KEY_FILE,file"`
	// Passkeys: relying party id and allowed origins; default to the host and origin of ADNEK_BASE_URL.
	PasskeyRPID    string   `env:"ADNEK_PASSKEY_RP_ID"`
	PasskeyOrigins []string `env:"ADNEK_PASSKEY_ORIGINS" envSeparator:","`
	// SMTP is optional (§5.9): smtp://user@host:587 (STARTTLS) or smtps://user@host:465.
	SMTPURL          string `env:"ADNEK_SMTP_URL"`
	SMTPPassword     string `env:"ADNEK_SMTP_PASSWORD"`
	SMTPPasswordFile string `env:"ADNEK_SMTP_PASSWORD_FILE,file"`
	MailFrom         string `env:"ADNEK_MAIL_FROM"`
	// Headless first admin (§5.9), applied at start only while no user exists.
	AdminEmail        string `env:"ADNEK_ADMIN_EMAIL"`
	AdminPassword     string `env:"ADNEK_ADMIN_PASSWORD"`
	AdminPasswordFile string `env:"ADNEK_ADMIN_PASSWORD_FILE,file"`
	AdminOrg          string `env:"ADNEK_ADMIN_ORG"`
	// Headless first website (GitOps), created at start only while the instance's one organization has no website or
	// app (none at all: an organization named ADNEK_ADMIN_ORG or "Default" is created with it). Empty name: the
	// domain; empty timezone UTC, empty currency EUR.
	BootstrapSiteDomain       string   `env:"ADNEK_BOOTSTRAP_SITE_DOMAIN"`
	BootstrapSiteName         string   `env:"ADNEK_BOOTSTRAP_SITE_NAME"`
	BootstrapSiteTrackingHost string   `env:"ADNEK_BOOTSTRAP_SITE_TRACKING_HOST"`
	BootstrapSiteAllowedHosts []string `env:"ADNEK_BOOTSTRAP_SITE_ALLOWED_HOSTS" envSeparator:","`
	BootstrapSiteTimezone     string   `env:"ADNEK_BOOTSTRAP_SITE_TIMEZONE"`
	BootstrapSiteCurrency     string   `env:"ADNEK_BOOTSTRAP_SITE_CURRENCY"`
	// OAuthDCR enables Dynamic Client Registration for MCP clients without metadata documents (U8:
	// default on until 2027-07). The authorization server itself runs whenever ADNEK_BASE_URL is https (or loopback).
	OAuthDCR bool `env:"ADNEK_OAUTH_DCR" envDefault:"true"`
	// AllowOrgCreate lets every signed-in user create organizations (POST /api/v1/orgs); false: instance admins
	// only. Self-hosted default true; a SaaS front sets false and creates orgs at sign-up.
	AllowOrgCreate bool `env:"ADNEK_ALLOW_ORG_CREATE" envDefault:"true"`
	// SSOPrivateIssuers lets single sign-on reach identity providers on private addresses and over http (an internal
	// Keycloak or ADFS); off, issuer requests go through the SSRF guard like webhooks.
	SSOPrivateIssuers bool `env:"ADNEK_SSO_PRIVATE_ISSUERS"`
	// ExportAllowedEndpoints are the hosts (host or host:port) the raw data export may write to on private addresses
	// and over http (an in-cluster MinIO); every other export endpoint must be https on a public address (SSRF guard).
	ExportAllowedEndpoints []string `env:"ADNEK_EXPORT_ALLOWED_ENDPOINTS" envSeparator:","`
	// ExportPrivateEndpoints (deprecated) allows every export endpoint on private addresses and over http, so any org
	// admin can reach the cluster network; use ExportAllowedEndpoints.
	ExportPrivateEndpoints bool `env:"ADNEK_EXPORT_PRIVATE_ENDPOINTS"`
	// AuditRetentionMonths is how long audit events are kept; gdpr.* and instance.* events at least 36 months.
	// 0 keeps everything.
	AuditRetentionMonths int `env:"ADNEK_AUDIT_RETENTION_MONTHS" envDefault:"13"`
	// Session recordings (docs/tracking/recordings.md). With an S3 endpoint the chunks go to that bucket (an
	// S3-compatible store: AWS, MinIO, R2, Ceph …); without one they stay in ClickHouse.
	RecordingsS3Endpoint      string `env:"ADNEK_RECORDINGS_S3_ENDPOINT"`
	RecordingsS3Bucket        string `env:"ADNEK_RECORDINGS_S3_BUCKET"`
	RecordingsS3Region        string `env:"ADNEK_RECORDINGS_S3_REGION" envDefault:"us-east-1"`
	RecordingsS3AccessKey     string `env:"ADNEK_RECORDINGS_S3_ACCESS_KEY"`
	RecordingsS3SecretKey     string `env:"ADNEK_RECORDINGS_S3_SECRET_KEY"`
	RecordingsS3SecretKeyFile string `env:"ADNEK_RECORDINGS_S3_SECRET_KEY_FILE,file"`
	// RecordingsRetentionDays is how long recordings are kept (1-180); RecordingsMaxMB and RecordingsSiteDayMB cap the
	// compressed size of one recording and of one site per UTC day (0: no cap).
	RecordingsRetentionDays int `env:"ADNEK_RECORDINGS_RETENTION_DAYS" envDefault:"30"`
	RecordingsMaxMB         int `env:"ADNEK_RECORDINGS_MAX_MB" envDefault:"10"`
	RecordingsSiteDayMB     int `env:"ADNEK_RECORDINGS_SITE_DAY_MB" envDefault:"1024"`
	// SourceURL is where /source (linked from About) sends users for the source code of this instance (AGPL-3.0
	// §13). Operators who run a modified version must point it at their own source.
	SourceURL string `env:"ADNEK_SOURCE_URL" envDefault:"https://github.com/adnek-com/adnek"`
}

// Load reads the configuration from the environment and validates it.
func Load() (Config, error) {
	var c Config
	if err := env.Parse(&c); err != nil {
		return Config{}, fmt.Errorf("parse env: %w", err)
	}
	// env does not trim slice items: "api, web" must mean "web", not " web".
	roles := c.Roles[:0]
	for _, r := range c.Roles {
		if r = strings.TrimSpace(r); r != "" {
			roles = append(roles, r)
		}
	}
	c.Roles = roles
	// Secret files win over nothing, never over an explicit value; trailing newlines from editors are dropped.
	for _, f := range []struct{ val, file *string }{
		{&c.SecretKey, &c.SecretKeyFile}, {&c.SMTPPassword, &c.SMTPPasswordFile}, {&c.AdminPassword, &c.AdminPasswordFile},
		{&c.SecretKeyPrevious, &c.SecretKeyPreviousFile}, {&c.PseudonymKey, &c.PseudonymKeyFile},
		{&c.RecordingsS3SecretKey, &c.RecordingsS3SecretKeyFile},
	} {
		if *f.val == "" {
			*f.val = strings.TrimRight(*f.file, "\r\n")
		}
		*f.file = ""
	}
	// No path, no geo: ADNEK_GEOIP_PATH= turns geo off also where the compose files preset ADNEK_GEOIP_URL.
	if c.GeoIPPath == "" {
		c.GeoIPURL = ""
	}
	return c, c.Validate()
}

// Key returns the decoded ADNEK_SECRET_KEY, or nil when it is not set.
func (c Config) Key() ([]byte, error) { return decodeKey("ADNEK_SECRET_KEY", c.SecretKey) }

// PreviousKey returns the decoded ADNEK_SECRET_KEY_PREVIOUS (nil = not set): it opens old sealed secrets and verifies
// embed tokens it signed before the rotation (app.embedAuth).
func (c Config) PreviousKey() ([]byte, error) {
	return decodeKey("ADNEK_SECRET_KEY_PREVIOUS", c.SecretKeyPrevious)
}

// PseudonymKeyBytes returns the key of user-id pseudonyms, audit id hashes and visit links: ADNEK_PSEUDONYM_KEY,
// else ADNEK_SECRET_KEY (nil = neither is set).
func (c Config) PseudonymKeyBytes() ([]byte, error) {
	if c.PseudonymKey != "" {
		return decodeKey("ADNEK_PSEUDONYM_KEY", c.PseudonymKey)
	}
	return c.Key()
}

func decodeKey(name, v string) ([]byte, error) {
	if v == "" {
		return nil, nil
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(strings.TrimSpace(v)); err == nil && len(b) == 32 {
			return b, nil
		}
	}
	return nil, errors.New(name + " must be 32 random bytes, base64 encoded (generate one with: openssl rand -base64 32)")
}

// Passkey returns the WebAuthn relying party id and origins, derived from ADNEK_BASE_URL unless set.
func (c Config) Passkey() (rpID string, origins []string) {
	rpID, origins = c.PasskeyRPID, c.PasskeyOrigins
	if u, err := url.Parse(c.BaseURL); err == nil && u.Host != "" {
		if rpID == "" {
			rpID = u.Hostname()
		}
		if len(origins) == 0 {
			origins = []string{u.Scheme + "://" + u.Host}
		}
	}
	return rpID, origins
}

// AdminHostnames are the hosts that serve the full surface (UI, REST, MCP, OAuth): the host of ADNEK_BASE_URL and
// ADNEK_ADMIN_HOSTS, lower case without port.
func (c Config) AdminHostnames() []string {
	var out []string
	if u, err := url.Parse(c.BaseURL); err == nil && u.Hostname() != "" {
		out = append(out, strings.ToLower(u.Hostname()))
	}
	for _, h := range c.AdminHosts {
		if h = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), ".")); h != "" && !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return out
}

// InstanceID identifies this adnek installation: every process of it derives the same value from ADNEK_BASE_URL.
// /healthz sends it in the adnek-Instance header, so the tracking host check can tell that a host reaches this
// instance and not, say, the website's own server. Not a secret, but with ADNEK_SECRET_KEY only the check's signed
// request gets it (auth.InstanceProbe), so it cannot link a tracking host to the instance.
func (c Config) InstanceID() string {
	sum := sha256.Sum256([]byte("adnek-instance:" + strings.TrimRight(c.BaseURL, "/")))
	return hex.EncodeToString(sum[:8])
}

// HasRole reports whether the process runs role r. "all" matches every role.
func (c Config) HasRole(r string) bool {
	return slices.Contains(c.Roles, RoleAll) || slices.Contains(c.Roles, r)
}

// Validate checks role names and deployment-mode constraints.
func (c Config) Validate() error {
	var errs []error
	if len(c.Roles) == 0 {
		errs = append(errs, errors.New("ADNEK_ROLES: at least one role required"))
	}
	for _, r := range c.Roles {
		if !slices.Contains(knownRoles, r) {
			errs = append(errs, fmt.Errorf("ADNEK_ROLES: unknown role %q (known: %s)", r, strings.Join(knownRoles, ",")))
		}
	}
	pipeline := c.HasRole(RoleCollector) || c.HasRole(RoleWorker)
	query := c.HasRole(RoleAPI) || c.HasRole(RoleMCP)
	if (pipeline || query) && c.PostgresURL == "" {
		errs = append(errs, errors.New("ADNEK_POSTGRES_URL is required, e.g. postgres://adnek:PASSWORD@localhost:5432/adnek?sslmode=disable"))
	}
	if (query || c.HasRole(RoleWorker)) && c.ClickHouseURL == "" {
		errs = append(errs, errors.New("ADNEK_CLICKHOUSE_URL is required, e.g. clickhouse://adnek:PASSWORD@localhost:9000/adnek"))
	}
	if pipeline && c.NATSURL == "" && !(c.HasRole(RoleCollector) && c.HasRole(RoleWorker)) {
		errs = append(errs, errors.New("ADNEK_NATS_URL is required when collector and worker run in separate processes (embedded NATS only works in one process)"))
	}
	if c.QueueMaxBytes != 0 && c.QueueMaxBytes < 1<<20 {
		errs = append(errs, errors.New("ADNEK_QUEUE_MAX_BYTES must be 0 (automatic) or at least 1048576 (1 MiB)"))
	}
	if c.MCPQueryTimeout < 0 || c.MCPMaxBytesPerQuery < 0 {
		errs = append(errs, errors.New("ADNEK_MCP_QUERY_TIMEOUT and ADNEK_MCP_MAX_BYTES_PER_QUERY must not be negative"))
	}
	if c.ClickHouseRequireRowPolicies && query && c.ClickHouseReadURL == "" {
		errs = append(errs, errors.New("ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES needs ADNEK_CLICKHOUSE_READ_URL: the row policies apply to the read user"))
	}
	if c.IngestBatchSize <= 0 {
		errs = append(errs, errors.New("ADNEK_INGEST_BATCH_SIZE must be > 0"))
	}
	if c.SessionTimeout <= 0 {
		errs = append(errs, errors.New("ADNEK_SESSION_TIMEOUT must be > 0"))
	}
	if c.IngestFlushInterval <= 0 {
		errs = append(errs, errors.New("ADNEK_INGEST_FLUSH_INTERVAL must be > 0"))
	}
	if c.SiteRefreshInterval <= 0 {
		errs = append(errs, errors.New("ADNEK_SITE_REFRESH_INTERVAL must be > 0"))
	}
	if c.QueryTimeout <= 0 { // 0 would fail every analytics query at once
		errs = append(errs, errors.New("ADNEK_QUERY_TIMEOUT must be > 0"))
	}
	if c.ShutdownTimeout <= 0 { // 0 would abort every in-flight request on shutdown
		errs = append(errs, errors.New("ADNEK_SHUTDOWN_TIMEOUT must be > 0"))
	}
	if c.NATSReplicas < 1 || c.NATSReplicas > 5 {
		errs = append(errs, errors.New("ADNEK_NATS_REPLICAS must be between 1 and 5"))
	}
	if c.CollectorRate < 0 || c.CollectorBurst < 0 || c.IngestRate < 0 || c.IngestBurst < 0 || c.ExceptionRate < 0 ||
		c.ExceptionBurst < 0 || c.QueryConcurrencyPerOrg < 0 || c.QueryConcurrencyTotal < 0 || c.WebhookMaxPerHour < 0 ||
		c.SessionMaxBytes < 0 {
		errs = append(errs, errors.New("rates, bursts, concurrency limits, ADNEK_WEBHOOK_MAX_PER_HOUR and ADNEK_SESSION_MAX_BYTES must not be negative (0 disables a limit)"))
	}
	if _, err := c.Key(); err != nil {
		errs = append(errs, err)
	}
	if _, err := c.PreviousKey(); err != nil {
		errs = append(errs, err)
	}
	if _, err := c.PseudonymKeyBytes(); err != nil {
		errs = append(errs, err)
	}
	if c.SecretKeyPrevious != "" && c.PseudonymKey == "" { // the pseudonyms would follow the new key and miss old data
		errs = append(errs, errors.New("ADNEK_PSEUDONYM_KEY must be set while ADNEK_SECRET_KEY_PREVIOUS is: pin it to the "+
			"key user-id pseudonyms were made with (the previous key), or GDPR lookups by user id miss older data"))
	}
	if u, err := url.Parse(c.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		errs = append(errs, errors.New("ADNEK_BASE_URL must be an absolute http(s) URL, e.g. https://analytics.example.com"))
	}
	if c.SMTPURL != "" && c.MailFrom == "" {
		errs = append(errs, errors.New("ADNEK_MAIL_FROM is required with ADNEK_SMTP_URL"))
	}
	// A password without an email is ignored: Coolify always generates one (SERVICE_PASSWORD_64_ADMIN) while the
	// email stays optional.
	if c.AdminEmail != "" && c.AdminPassword == "" {
		errs = append(errs, errors.New("ADNEK_ADMIN_EMAIL needs ADNEK_ADMIN_PASSWORD (or ADNEK_ADMIN_PASSWORD_FILE)"))
	}
	if c.BootstrapSiteDomain == "" && (c.BootstrapSiteName != "" || c.BootstrapSiteTrackingHost != "" ||
		len(c.BootstrapSiteAllowedHosts) > 0 || c.BootstrapSiteTimezone != "" || c.BootstrapSiteCurrency != "") {
		errs = append(errs, errors.New("ADNEK_BOOTSTRAP_SITE_* needs ADNEK_BOOTSTRAP_SITE_DOMAIN"))
	}
	if u, err := url.Parse(c.SourceURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		errs = append(errs, errors.New("ADNEK_SOURCE_URL must be an absolute http(s) URL of the source code"))
	}
	if c.RecordingsRetentionDays < 1 || c.RecordingsRetentionDays > 180 {
		errs = append(errs, errors.New("ADNEK_RECORDINGS_RETENTION_DAYS must be between 1 and 180"))
	}
	if c.RecordingsMaxMB < 0 || c.RecordingsSiteDayMB < 0 {
		errs = append(errs, errors.New("ADNEK_RECORDINGS_MAX_MB and ADNEK_RECORDINGS_SITE_DAY_MB must be >= 0"))
	}
	if c.RecordingsS3Endpoint != "" {
		u, err := url.Parse(c.RecordingsS3Endpoint)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || strings.Trim(u.Path, "/") != "" {
			errs = append(errs, errors.New("ADNEK_RECORDINGS_S3_ENDPOINT must be an http(s) URL without a path, e.g. https://s3.eu-central-1.amazonaws.com"))
		}
		if c.RecordingsS3Bucket == "" || c.RecordingsS3AccessKey == "" || c.RecordingsS3SecretKey == "" {
			errs = append(errs, errors.New("ADNEK_RECORDINGS_S3_ENDPOINT needs ADNEK_RECORDINGS_S3_BUCKET, _ACCESS_KEY and _SECRET_KEY"))
		}
	}
	if c.AuditRetentionMonths < 0 || c.AuditRetentionMonths > 1200 {
		errs = append(errs, errors.New("ADNEK_AUDIT_RETENTION_MONTHS must be between 1 and 1200 months, or 0 to keep audit events forever"))
	}
	return errors.Join(errs...)
}
