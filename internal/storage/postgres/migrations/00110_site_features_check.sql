-- +goose Up
-- 00101 rebuilt the feature checks from the 00083 list plus errors and so dropped heatmaps (00087), forms and media
-- (00088) and recordings (00089): none of them could be switched on. The checks below list every feature of
-- sites.AllFeatures (modules spells internal_search as search, see the sync trigger of 00062);
-- TestFeatureChecksMatchCode fails when a later migration disagrees with the code.
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_features_check;
ALTER TABLE sites ADD CONSTRAINT sites_features_check
    CHECK (features <@ '{ecommerce,subscriptions,funnels,behavior,performance,errors,internal_search,content,forms,media,heatmaps,insights,app,recordings}'::text[]);
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_modules_check;
ALTER TABLE sites ADD CONSTRAINT sites_modules_check
    CHECK (modules <@ '{ecommerce,subscriptions,funnels,behavior,performance,errors,search,content,forms,media,heatmaps,insights,app,recordings}'::text[]);

-- +goose Down
UPDATE sites SET
    features = array_remove(array_remove(array_remove(array_remove(features, 'heatmaps'), 'forms'), 'media'), 'recordings'),
    modules = array_remove(array_remove(array_remove(array_remove(modules, 'heatmaps'), 'forms'), 'media'), 'recordings');
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_features_check;
ALTER TABLE sites ADD CONSTRAINT sites_features_check
    CHECK (features <@ '{ecommerce,funnels,behavior,performance,internal_search,content,insights,app,subscriptions,errors}'::text[]);
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_modules_check;
ALTER TABLE sites ADD CONSTRAINT sites_modules_check
    CHECK (modules <@ '{ecommerce,funnels,behavior,performance,search,content,insights,app,subscriptions,errors}'::text[]);
