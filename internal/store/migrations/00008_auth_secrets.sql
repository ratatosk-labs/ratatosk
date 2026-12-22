-- +goose Up
-- Secrets ratatosk makes itself (SPEC §10): the session key when RATATOSK_SESSION_KEY is unset and the
-- local admin's password hash.
CREATE TABLE auth_secrets (
    name  TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

-- +goose Down
DROP TABLE auth_secrets;
