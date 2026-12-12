-- +goose Up
-- UI language: '' = not chosen yet, so the web app adopts the browser's language once and emails
-- follow it. Until now only 'en' existed and nobody could choose, so every stored 'en' is "not chosen".
ALTER TABLE users ALTER COLUMN locale SET DEFAULT '';
UPDATE users SET locale = '' WHERE locale = 'en';

-- +goose Down
UPDATE users SET locale = 'en' WHERE locale = '';
ALTER TABLE users ALTER COLUMN locale SET DEFAULT 'en';
