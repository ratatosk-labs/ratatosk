-- +goose Up
-- Requests are pruned by age on every insert.
CREATE INDEX indexer_requests_prune ON indexer_requests (at);

-- +goose Down
DROP INDEX indexer_requests_prune;
