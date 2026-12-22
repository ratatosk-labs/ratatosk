-- name: InsertItem :one
INSERT INTO items (kind, series_type, tvdb_id, tmdb_id, imdb_id, anidb_id, title, sort_title, year, status,
                   monitored, profile, path, added_at, added_by, last_refreshed_at, metadata_json, provider, episode_group)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetItem :one
SELECT * FROM items WHERE id = ?;

-- name: GetSeriesByTvdb :one
SELECT * FROM items WHERE kind = 'series' AND tvdb_id = ? ORDER BY provider = 'tvdb' DESC, id LIMIT 1;

-- name: GetSeriesByTmdb :one
SELECT * FROM items WHERE kind = 'series' AND provider = 'tmdb' AND tmdb_id = ?;

-- name: GetMovieByTmdb :one
SELECT * FROM items WHERE kind = 'movie' AND tmdb_id = ?;

-- name: ListItems :many
SELECT * FROM items WHERE kind = ? ORDER BY sort_title;

-- name: UpdateItemMetadata :exec
UPDATE items SET title = ?, sort_title = ?, year = ?, status = ?, tvdb_id = ?, tmdb_id = ?, imdb_id = ?, anidb_id = ?,
                 metadata_json = ?, last_refreshed_at = ?
WHERE id = ?;

-- name: UpdateItemSettings :exec
UPDATE items SET monitored = ?, profile = ?, path = ?, series_type = ? WHERE id = ?;

-- name: SetItemSearched :exec
UPDATE items SET last_search_at = ? WHERE id = ?;

-- name: DeleteItem :exec
DELETE FROM items WHERE id = ?;

-- name: SetItemIDs :exec
UPDATE items SET tvdb_id = ?, tmdb_id = ? WHERE id = ?;

-- name: ListAllItems :many
SELECT * FROM items ORDER BY sort_title;

-- name: ListItemPaths :many
SELECT id, path FROM items;

-- name: SetSeriesSource :exec
UPDATE items SET provider = ?, tvdb_id = ?, tmdb_id = ?, episode_group = ? WHERE id = ?;

-- name: SetTvdbNumbering :exec
UPDATE items SET tvdb_numbering = ? WHERE id = ?;

-- name: ListSeriesByProvider :many
SELECT * FROM items WHERE kind = 'series' AND provider = ? ORDER BY sort_title;

-- name: GetSeriesWithTmdb :one
SELECT * FROM items WHERE kind = 'series' AND tmdb_id = ? ORDER BY provider = 'tmdb' DESC, id LIMIT 1;

-- name: SetOrderCheck :exec
UPDATE items SET order_check = ? WHERE id = ?;

-- name: ListOrderChecks :many
SELECT id, title, episode_group, order_check, order_dismissed FROM items WHERE order_check != '' ORDER BY sort_title;

-- name: SetOrderDismissed :exec
UPDATE items SET order_dismissed = ? WHERE id = ?;
