-- +goose Up
-- M11: a series' metadata comes from TMDB or TheTVDB; TMDB series may follow an
-- episode group. TMDB series keep TMDB's tvdb id too, which need not be unique.
ALTER TABLE items ADD COLUMN provider TEXT NOT NULL DEFAULT '';
ALTER TABLE items ADD COLUMN episode_group TEXT NOT NULL DEFAULT '';
UPDATE items SET provider = 'tvdb' WHERE kind = 'series';
DROP INDEX items_tvdb;
CREATE UNIQUE INDEX items_tvdb ON items (tvdb_id) WHERE kind = 'series' AND provider != 'tmdb';
CREATE UNIQUE INDEX items_series_tmdb ON items (tmdb_id) WHERE kind = 'series' AND provider = 'tmdb';

-- +goose Down
DROP INDEX items_series_tmdb;
DROP INDEX items_tvdb;
CREATE UNIQUE INDEX items_tvdb ON items (tvdb_id) WHERE kind = 'series';
ALTER TABLE items DROP COLUMN episode_group;
ALTER TABLE items DROP COLUMN provider;
