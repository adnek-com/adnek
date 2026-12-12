-- +goose Up
-- Visit goals (visit_duration: seconds, pages_per_visit: pageviews; the number is match_value) and manual goals
-- (the tracker's goal command, event goal:<id>; no match_value). Still evaluated at query time.
ALTER TABLE goals DROP CONSTRAINT goals_match_type_check;
ALTER TABLE goals ADD CONSTRAINT goals_match_type_check CHECK (match_type IN ('path_equals', 'path_starts_with',
    'path_contains', 'event_name', 'visit_duration', 'pages_per_visit', 'manual'));
ALTER TABLE goals DROP CONSTRAINT goals_match_value_check;
ALTER TABLE goals ADD CONSTRAINT goals_match_value_check CHECK ((match_value <> '' OR match_type = 'manual')
    AND char_length(match_value) <= 512);

-- +goose Down
DELETE FROM goals WHERE match_type IN ('visit_duration', 'pages_per_visit', 'manual');
ALTER TABLE goals DROP CONSTRAINT goals_match_value_check;
ALTER TABLE goals ADD CONSTRAINT goals_match_value_check CHECK (match_value <> '' AND char_length(match_value) <= 512);
ALTER TABLE goals DROP CONSTRAINT goals_match_type_check;
ALTER TABLE goals ADD CONSTRAINT goals_match_type_check CHECK (match_type IN ('path_equals', 'path_starts_with',
    'path_contains', 'event_name'));
