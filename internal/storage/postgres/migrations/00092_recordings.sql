-- +goose Up
-- Session recordings (docs/tracking/recordings.md): the feature, and two privacy settings per site. The sync trigger
-- of 00062 copies features into modules, so both checks allow it; old pods never write it and read an unknown
-- feature as off.
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_features_check;
ALTER TABLE sites ADD CONSTRAINT sites_features_check
    CHECK (features <@ '{ecommerce,funnels,behavior,performance,internal_search,content,insights,app,subscriptions,recordings}'::text[]);
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_modules_check;
ALTER TABLE sites ADD CONSTRAINT sites_modules_check
    CHECK (modules <@ '{ecommerce,funnels,behavior,performance,search,content,insights,app,subscriptions,recordings}'::text[]);
ALTER TABLE sites
    ADD COLUMN recording_sample_rate integer NOT NULL DEFAULT 10 CHECK (recording_sample_rate BETWEEN 1 AND 100),
    ADD COLUMN recording_unmask_text boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE sites DROP COLUMN recording_sample_rate, DROP COLUMN recording_unmask_text;
UPDATE sites SET features = array_remove(features, 'recordings'), modules = array_remove(modules, 'recordings');
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_features_check;
ALTER TABLE sites ADD CONSTRAINT sites_features_check
    CHECK (features <@ '{ecommerce,funnels,behavior,performance,internal_search,content,insights,app,subscriptions}'::text[]);
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_modules_check;
ALTER TABLE sites ADD CONSTRAINT sites_modules_check
    CHECK (modules <@ '{ecommerce,funnels,behavior,performance,search,content,insights,app,subscriptions}'::text[]);
