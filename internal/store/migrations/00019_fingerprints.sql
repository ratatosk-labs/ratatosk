-- +goose Up
-- A file is known by its bytes: size plus a hash of samples. fingerprints keeps
-- what came from the release of every file ever recorded, so a file found again
-- (moved, renamed, a folder imported again) gets it back. No FKs: it outlives files.
ALTER TABLE files ADD COLUMN fingerprint TEXT NOT NULL DEFAULT '';
CREATE TABLE fingerprints (
    fingerprint   TEXT PRIMARY KEY,
    quality       TEXT    NOT NULL,
    version       INTEGER NOT NULL DEFAULT 1,
    real          INTEGER NOT NULL DEFAULT 0,
    release_group TEXT    NOT NULL DEFAULT '',
    release_title TEXT    NOT NULL DEFAULT '',
    parse_json    TEXT    NOT NULL DEFAULT '{}',
    recorded_at   TEXT    NOT NULL
);

-- +goose Down
DROP TABLE fingerprints;
ALTER TABLE files DROP COLUMN fingerprint;
