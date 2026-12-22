-- +goose Up
-- A TMDB series' episode order check: aired episodes of TMDB's own
-- order its episode group lacks, and an order XEM confirms as TheTVDB's. JSON, '' when fine.
ALTER TABLE items ADD COLUMN order_check TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE items DROP COLUMN order_check;
