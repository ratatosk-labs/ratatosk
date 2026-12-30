-- name: UpsertFile :one
INSERT INTO files (item_id, rel_path, size, quality, version, real, release_group, cf_score, release_title, parse_json, imported_at, fingerprint)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (item_id, rel_path) DO UPDATE SET
    size = excluded.size, quality = excluded.quality, version = excluded.version, real = excluded.real,
    release_group = excluded.release_group,
    release_title = excluded.release_title, parse_json = excluded.parse_json, fingerprint = excluded.fingerprint,
    tracks_json = CASE WHEN files.fingerprint = excluded.fingerprint THEN files.tracks_json ELSE '' END,
    problem = CASE WHEN files.fingerprint = excluded.fingerprint THEN files.problem ELSE '' END
RETURNING id;

-- name: UpsertFingerprint :exec
INSERT INTO fingerprints (fingerprint, quality, version, real, release_group, release_title, parse_json, recorded_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (fingerprint) DO UPDATE SET quality = excluded.quality, version = excluded.version, real = excluded.real,
    release_group = excluded.release_group, release_title = excluded.release_title, parse_json = excluded.parse_json,
    recorded_at = excluded.recorded_at;

-- name: GetFingerprint :one
SELECT * FROM fingerprints WHERE fingerprint = ?;

-- name: SetFileFingerprint :exec
UPDATE files SET fingerprint = ? WHERE id = ?;

-- name: ListFilesWithoutFingerprint :many
SELECT f.*, i.path AS item_path FROM files f JOIN items i ON i.id = f.item_id WHERE f.fingerprint = '' ORDER BY f.id;

-- name: ListFiles :many
SELECT * FROM files WHERE item_id = ? ORDER BY rel_path;

-- name: DeleteFile :exec
DELETE FROM files WHERE id = ?;

-- name: UpsertMovieMeta :exec
INSERT INTO movie_meta (item_id, digital_release, physical_release, cinema_release) VALUES (?, ?, ?, ?)
ON CONFLICT (item_id) DO UPDATE SET digital_release = excluded.digital_release,
    physical_release = excluded.physical_release, cinema_release = excluded.cinema_release;

-- name: GetMovieMeta :one
SELECT * FROM movie_meta WHERE item_id = ?;

-- name: ListAllFiles :many
SELECT * FROM files ORDER BY item_id, id;

-- name: ListAllMovieMeta :many
SELECT * FROM movie_meta;

-- name: GetFile :one
SELECT * FROM files WHERE id = ?;

-- name: MoveFile :exec
UPDATE files SET item_id = ?, rel_path = ? WHERE id = ?;

-- name: SetFileTracks :exec
UPDATE files SET tracks_json = ?, problem = ? WHERE id = ?;

-- name: SetFileProblem :exec
UPDATE files SET problem = ? WHERE id = ?;

-- name: ListFileProblems :many
SELECT f.id, f.item_id, f.rel_path, f.size, f.problem, i.title, i.kind, i.path
FROM files f JOIN items i ON i.id = f.item_id WHERE f.problem != '' ORDER BY i.title, f.rel_path;

-- name: ListUnreadFiles :many
-- Files not read yet, and those found cut off or unreadable: read again, so a
-- file replaced or repaired in place clears its problem.
SELECT f.id, f.rel_path, f.tracks_json, f.problem, i.path FROM files f JOIN items i ON i.id = f.item_id
WHERE f.tracks_json = '' OR (f.problem != '' AND f.problem != 'missing on disk') ORDER BY f.id LIMIT ?;

-- name: SetFileSubFiles :exec
UPDATE files SET sub_files_json = ? WHERE id = ?;

-- name: ListFileFolders :many
-- Every file with its item's folder (item_id 0: all items), for reading the
-- subtitle files next to them and whether they are still there.
SELECT f.id, f.rel_path, f.sub_files_json, f.problem, i.path FROM files f JOIN items i ON i.id = f.item_id
WHERE CAST(sqlc.arg(item_id) AS INTEGER) = 0 OR f.item_id = CAST(sqlc.arg(item_id) AS INTEGER) ORDER BY f.item_id, f.rel_path;
