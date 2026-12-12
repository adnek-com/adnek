-- +goose Up
-- Per-user UI preferences that follow the user across browsers: for now the open state of
-- the report navigation groups, keyed "<profile>:<group>". One small JSON object per user.
CREATE TABLE user_preferences (
    user_id    bigint PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    nav_groups jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(nav_groups) = 'object'),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE user_preferences;
