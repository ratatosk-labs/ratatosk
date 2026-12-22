-- +goose Up
-- Audio and subtitle languages read from the file's headers (tracks.Tracks
-- as JSON); '' until read, '{}' when the container is not supported.
ALTER TABLE files ADD COLUMN tracks_json TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE files DROP COLUMN tracks_json;
