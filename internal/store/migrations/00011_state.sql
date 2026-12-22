-- +goose Up
-- What jobs remember across restarts: each RSS feed's newest release (Sonarr's
-- LastRssSyncReleaseInfo) and when a job last ran.
CREATE TABLE state (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

-- +goose Down
DROP TABLE state;
