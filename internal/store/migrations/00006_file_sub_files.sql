-- +goose Up
-- Languages of the subtitle files next to a file (JSON list of codes), read
-- from its folder by the hourly tracks job and rescans, so the item page does
-- not list folders on the share; '' until read.
ALTER TABLE files ADD COLUMN sub_files_json TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE files DROP COLUMN sub_files_json;
