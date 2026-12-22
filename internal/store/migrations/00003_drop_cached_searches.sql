-- +goose Up
-- Metadata searches are no longer cached; drop the rows earlier versions left.
DELETE FROM metadata_cache WHERE key LIKE '%/search/?%' OR key LIKE '%/search?q=%';

-- +goose Down
SELECT 1;
