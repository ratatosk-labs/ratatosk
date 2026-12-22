-- +goose Up
-- The TMDB episode group (or '' for TMDB's own order) whose XEM suggestion an
-- admin dismissed for this series; NULL when none.
ALTER TABLE items ADD COLUMN order_dismissed TEXT;

-- +goose Down
ALTER TABLE items DROP COLUMN order_dismissed;
