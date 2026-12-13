-- +goose Up
-- Channel values renamed (0.1.0 terminology): website -> other_websites, own_network -> own_websites. Rewrites the
-- saved filters that compare channel with an old value (segment syntax terms channel==… and channel!=…, also
-- inside an OR list) in segments, alerts, dashboard share links and saved reports. Dashboard widgets, goals, funnels
-- and scheduled reports store no filter values. The semantic layer still reads the old values in incoming filters
-- (semantic.channelAliases), so old pods' writes during the rollout keep working.
-- +goose StatementBegin
CREATE FUNCTION adnek_tmp_channel_filter(f text) RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT regexp_replace(regexp_replace(f,
        '(^|[;,])(channel(==|!=))website(?=$|[;,])', '\1\2other_websites', 'g'),
        '(^|[;,])(channel(==|!=))own_network(?=$|[;,])', '\1\2own_websites', 'g')
$$;
-- +goose StatementEnd

UPDATE segments SET filter = adnek_tmp_channel_filter(filter)
WHERE filter <> adnek_tmp_channel_filter(filter);
UPDATE alerts SET filter = adnek_tmp_channel_filter(filter)
WHERE filter <> adnek_tmp_channel_filter(filter);
UPDATE dashboard_shares SET filter = adnek_tmp_channel_filter(filter)
WHERE filter <> adnek_tmp_channel_filter(filter);
UPDATE custom_reports SET definition = jsonb_set(definition, '{filter}', to_jsonb(adnek_tmp_channel_filter(definition->>'filter')))
WHERE definition->>'filter' <> adnek_tmp_channel_filter(definition->>'filter');
DROP FUNCTION adnek_tmp_channel_filter(text);

-- +goose Down
-- Nothing to undo: the semantic layer reads both spellings.
SELECT 1;
