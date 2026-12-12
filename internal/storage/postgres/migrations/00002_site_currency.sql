-- +goose Up
-- ISO 4217 code of the site's revenue values; the application validates it against the code list.
ALTER TABLE sites ADD COLUMN currency text NOT NULL DEFAULT 'EUR' CHECK (currency ~ '^[A-Z]{3}$');

-- +goose Down
ALTER TABLE sites DROP COLUMN currency;
