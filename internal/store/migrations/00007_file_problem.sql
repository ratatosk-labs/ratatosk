-- +goose Up
-- Why a file cannot be used, set by the hourly tracks job and folder pass: missing on
-- disk, cut off (shorter than its container says) or unreadable; '' when fine.
ALTER TABLE files ADD COLUMN problem TEXT NOT NULL DEFAULT '';
-- every file is read once more, so files read before this are checked too
UPDATE files SET tracks_json = '';

-- +goose Down
ALTER TABLE files DROP COLUMN problem;
