-- +goose Up
-- Each request to an indexer (SPEC M9): the counts against its limits come
-- from here, so they survive restarts. Pruned after 7 days.
CREATE TABLE indexer_requests (
    indexer TEXT    NOT NULL,
    at      TEXT    NOT NULL,
    kind    TEXT    NOT NULL, -- rss, search, grab, caps
    ok      INTEGER NOT NULL,
    error   TEXT    NOT NULL DEFAULT '',
    ms      INTEGER NOT NULL
);
CREATE INDEX indexer_requests_at ON indexer_requests (indexer, at);

-- +goose Down
DROP TABLE indexer_requests;
