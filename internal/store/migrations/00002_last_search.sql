-- +goose Up
-- When an automatic search last ran for an episode or movie (the wanted job
-- searches the oldest first).
ALTER TABLE episodes ADD COLUMN last_search_at TEXT;
ALTER TABLE items ADD COLUMN last_search_at TEXT;

-- +goose Down
ALTER TABLE items DROP COLUMN last_search_at;
ALTER TABLE episodes DROP COLUMN last_search_at;
