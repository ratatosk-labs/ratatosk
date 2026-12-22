-- +goose Up
-- A profile taken out of use on the Profiles page stays, with its overrides, for when it is used again.
ALTER TABLE profile_selections ADD COLUMN stopped INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE profile_selections DROP COLUMN stopped;
