-- +goose Up
-- Heatmaps (docs/tracking/heatmaps.md): the feature heatmaps and the percent of page loads that capture heatmap data.
-- The sync trigger of 00062 copies features into modules, so both checks allow it; old pods never write it, read an
-- unknown feature as off and do not select the new column.
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_features_check;
ALTER TABLE sites ADD CONSTRAINT sites_features_check
    CHECK (features <@ '{ecommerce,funnels,behavior,performance,internal_search,content,insights,app,subscriptions,heatmaps}'::text[]);
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_modules_check;
ALTER TABLE sites ADD CONSTRAINT sites_modules_check
    CHECK (modules <@ '{ecommerce,funnels,behavior,performance,search,content,insights,app,subscriptions,heatmaps}'::text[]);
ALTER TABLE sites ADD COLUMN heatmap_sample smallint NOT NULL DEFAULT 10 CHECK (heatmap_sample BETWEEN 1 AND 100);

-- +goose Down
ALTER TABLE sites DROP COLUMN heatmap_sample;
UPDATE sites SET features = array_remove(features, 'heatmaps'), modules = array_remove(modules, 'heatmaps');
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_features_check;
ALTER TABLE sites ADD CONSTRAINT sites_features_check
    CHECK (features <@ '{ecommerce,funnels,behavior,performance,internal_search,content,insights,app,subscriptions}'::text[]);
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_modules_check;
ALTER TABLE sites ADD CONSTRAINT sites_modules_check
    CHECK (modules <@ '{ecommerce,funnels,behavior,performance,search,content,insights,app,subscriptions}'::text[]);
