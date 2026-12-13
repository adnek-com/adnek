-- +goose Up
-- Features forms and media (form and media analytics). The sync trigger of 00062 copies features into modules, so both
-- checks allow them; old pods never write them and read an unknown feature as off. heatmaps is from 00087.
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_features_check;
ALTER TABLE sites ADD CONSTRAINT sites_features_check
    CHECK (features <@ '{ecommerce,funnels,behavior,performance,internal_search,content,insights,app,subscriptions,heatmaps,forms,media}'::text[]);
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_modules_check;
ALTER TABLE sites ADD CONSTRAINT sites_modules_check
    CHECK (modules <@ '{ecommerce,funnels,behavior,performance,search,content,insights,app,subscriptions,heatmaps,forms,media}'::text[]);

-- +goose Down
UPDATE sites SET features = array_remove(array_remove(features, 'forms'), 'media'),
    modules = array_remove(array_remove(modules, 'forms'), 'media');
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_features_check;
ALTER TABLE sites ADD CONSTRAINT sites_features_check
    CHECK (features <@ '{ecommerce,funnels,behavior,performance,internal_search,content,insights,app,subscriptions,heatmaps}'::text[]);
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_modules_check;
ALTER TABLE sites ADD CONSTRAINT sites_modules_check
    CHECK (modules <@ '{ecommerce,funnels,behavior,performance,search,content,insights,app,subscriptions,heatmaps}'::text[]);