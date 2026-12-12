-- +goose NO TRANSACTION
-- +goose Up
-- Daily rollups (semantic/rollup.go). semantic.RollupJob computes a closed UTC day
-- of a site from the same rows and aggregates as the live path, once per change token of event_days (00009), and
-- reports read a day from here only while that token is current. Nothing is backfilled here: the job fills past days
-- in the background, newest first, and until then reports read them live.
--
-- kind e (event mode): visitors and visits as uniq states over the day's actions (all rows only, see rollupDims).
-- kind s (session mode): the visits starting that day; visit_count, bounces and duration_ms per visit, visitors as a
-- uniq state. dim is a dimension id ('' = all rows of the site), value its value. uniq states merge to exactly the
-- result of one pass over the same rows, so a range of days equals the live query.
CREATE TABLE IF NOT EXISTS rollup_days (
    org_id      UInt32,
    site_id     UInt32,
    day         Date,
    kind        LowCardinality(String),
    dim         LowCardinality(String),
    value       String,
    gen         UInt64, -- generation: one computation of the (site, day, kind), unix ms
    visitors    AggregateFunction(uniq, UInt64),
    visits      AggregateFunction(uniq, UInt64),
    visit_count UInt64,
    bounces     UInt64,
    duration_ms Int64,
    pageviews   UInt64,
    events      UInt64,
    outlinks    UInt64,
    downloads   UInt64
)
ENGINE = MergeTree
PARTITION BY toYYYYMM(day)
ORDER BY (org_id, site_id, kind, dim, day, value, gen)
-- Rows carry uniq states of up to 64K hashes each: small granules, so a query reads only the rows it needs.
SETTINGS index_granularity = 64;

-- One row per generation, written after its rollup_days rows (the commit marker), with the event_days token it was
-- computed for. The latest generation of a day is read; its rows are served while that token is current.
CREATE TABLE IF NOT EXISTS rollup_state (
    org_id  UInt32,
    site_id UInt32,
    day     Date,
    kind    LowCardinality(String),
    tok     UInt64,
    gen     UInt64
)
ENGINE = ReplacingMergeTree(gen)
ORDER BY (org_id, site_id, day, kind);

-- +goose Down
DROP TABLE IF EXISTS rollup_state;
DROP TABLE IF EXISTS rollup_days;
