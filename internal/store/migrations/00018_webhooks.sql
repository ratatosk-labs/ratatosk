-- +goose Up
-- Webhooks set up on the Integrations page. The URL is sealed (it often carries a
-- token); after is the last history row handled, so deliveries survive restarts.
CREATE TABLE webhooks (
    id         INTEGER PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    url        TEXT NOT NULL,
    events     TEXT NOT NULL,
    after      INTEGER NOT NULL,
    last_at    TEXT NOT NULL DEFAULT '',
    last_error TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);
-- The single API key is replaced by declared, named keys.
DELETE FROM auth_secrets WHERE name = 'api_key';

-- +goose Down
DROP TABLE webhooks;
