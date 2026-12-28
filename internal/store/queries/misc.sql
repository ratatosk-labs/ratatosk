-- name: InsertHistory :exec
INSERT INTO history (at, actor, actor_name, action, item_id, episode_id, file_id, data_json)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListHistoryForItem :many
SELECT * FROM history WHERE item_id = ? ORDER BY at DESC, id DESC;

-- name: GetCache :one
SELECT * FROM metadata_cache WHERE key = ?;

-- name: PutCache :exec
INSERT INTO metadata_cache (key, fetched_at, body) VALUES (?, ?, ?)
ON CONFLICT (key) DO UPDATE SET fetched_at = excluded.fetched_at, body = excluded.body;

-- name: InsertDownload :one
INSERT INTO downloads (client, client_id, release_json, decision_json, item_id, target_json, state, grabbed_at, grabbed_by)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ListDownloadsSince :many
SELECT * FROM downloads WHERE grabbed_at >= ? ORDER BY grabbed_at;

-- name: ListBlocklist :many
SELECT * FROM blocklist;

-- name: ListActiveDownloads :many
SELECT * FROM downloads
WHERE state IN ('queued', 'downloading', 'completed', 'importing')
ORDER BY id;

-- name: SetDownloadState :exec
UPDATE downloads SET state = ?, error = ? WHERE id = ?;

-- name: InsertBlocklist :exec
INSERT INTO blocklist (item_id, release_title, indexer, guid, reason, at, actor) VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: ListHistory :many
SELECT * FROM history
WHERE (sqlc.narg(item_id) IS NULL OR item_id = sqlc.narg(item_id))
  AND (sqlc.narg(actor) IS NULL OR actor = sqlc.narg(actor))
  AND (sqlc.narg(action) IS NULL OR action = sqlc.narg(action))
  AND (sqlc.narg(before) IS NULL OR id < sqlc.narg(before))
ORDER BY id DESC
LIMIT sqlc.arg(lim);

-- name: GetDownload :one
SELECT * FROM downloads WHERE id = ?;

-- name: DeleteBlocklist :exec
DELETE FROM blocklist WHERE id = ?;

-- name: ListHistoryAfter :many
SELECT * FROM history WHERE id > ? ORDER BY id LIMIT ?;

-- name: LastHistoryID :one
SELECT CAST(COALESCE(MAX(id), 0) AS INTEGER) FROM history;
