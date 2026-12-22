-- +goose Up
-- A TMDB series whose episode numbering XEM confirms as TheTVDB's: it then uses
-- XEM's scene numbering and names like a TVDB series (SPEC M11).
ALTER TABLE items ADD COLUMN tvdb_numbering BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
ALTER TABLE items DROP COLUMN tvdb_numbering;
