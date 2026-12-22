-- +goose Up
-- Files are read again for their media info (codecs, channels, HDR).
UPDATE files SET tracks_json = '';

-- +goose Down
SELECT 1;
