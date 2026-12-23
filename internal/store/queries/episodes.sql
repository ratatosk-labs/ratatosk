-- name: UpsertSeason :exec
INSERT INTO seasons (item_id, number, monitored) VALUES (?, ?, ?)
ON CONFLICT (item_id, number) DO NOTHING;

-- name: SetSeasonMonitored :exec
UPDATE seasons SET monitored = ? WHERE item_id = ? AND number = ?;

-- name: ListSeasons :many
SELECT * FROM seasons WHERE item_id = ? ORDER BY number;

-- name: UpsertEpisode :exec
-- New episodes take the season's monitored state; metadata refreshes keep
-- monitoring and file links.
INSERT INTO episodes (item_id, season, number, absolute, air_date, air_date_utc, runtime, title, monitored)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (item_id, season, number) DO UPDATE SET
    absolute = excluded.absolute, air_date = excluded.air_date, air_date_utc = excluded.air_date_utc,
    runtime = excluded.runtime, title = excluded.title;

-- name: ListEpisodes :many
SELECT * FROM episodes WHERE item_id = ? ORDER BY season, number;

-- name: DeleteEpisode :exec
DELETE FROM episodes WHERE id = ?;

-- name: SetEpisodeMonitored :exec
UPDATE episodes SET monitored = ? WHERE id = ?;

-- name: SetEpisodeFile :exec
UPDATE episodes SET file_id = ? WHERE id = ?;

-- name: ClearFileFromEpisodes :exec
UPDATE episodes SET file_id = NULL WHERE file_id = ?;

-- name: SetSceneNumbering :exec
UPDATE episodes SET scene_season = ?, scene_episode = ?, scene_absolute = ?, unverified_scene = ?
WHERE id = ?;

-- name: ClearSceneNumbering :exec
UPDATE episodes SET scene_season = NULL, scene_episode = NULL, scene_absolute = NULL, unverified_scene = FALSE
WHERE item_id = ?;

-- name: ListAllEpisodes :many
SELECT * FROM episodes ORDER BY item_id, season, number;

-- name: SetEpisodeSearched :exec
UPDATE episodes SET last_search_at = ? WHERE id = ?;

-- name: ListAllSeasons :many
SELECT * FROM seasons ORDER BY item_id, number;

-- name: SetSeasonEpisodesMonitored :exec
UPDATE episodes SET monitored = ? WHERE item_id = ? AND season = ?;

-- name: GetEpisode :one
SELECT * FROM episodes WHERE id = ?;

-- name: SetSeriesSeasonsMonitored :exec
-- Turning a series on leaves specials (season 0) as they are.
UPDATE seasons SET monitored = sqlc.arg(monitored)
WHERE item_id = sqlc.arg(item_id) AND (number > 0 OR NOT sqlc.arg(monitored));

-- name: SetSeriesEpisodesMonitored :exec
UPDATE episodes SET monitored = sqlc.arg(monitored)
WHERE item_id = sqlc.arg(item_id) AND (season > 0 OR NOT sqlc.arg(monitored));

-- name: DeleteSeriesEpisodes :exec
DELETE FROM episodes WHERE item_id = ?;

-- name: DeleteEmptySeasons :exec
DELETE FROM seasons WHERE seasons.item_id = ? AND number NOT IN (SELECT season FROM episodes WHERE episodes.item_id = seasons.item_id);

-- name: MonitorEpisodesWithFiles :exec
-- Library import: only what is on disk is monitored.
UPDATE episodes SET monitored = (file_id IS NOT NULL) WHERE item_id = ?;

-- name: MonitorSeasonsWithFiles :exec
UPDATE seasons SET monitored = EXISTS (
    SELECT 1 FROM episodes e WHERE e.item_id = seasons.item_id AND e.season = seasons.number AND e.file_id IS NOT NULL
) WHERE seasons.item_id = sqlc.arg(item_id);

-- name: MonitorSeasonsWithMonitored :exec
-- A season is monitored when any of its episodes is (after a source change).
UPDATE seasons SET monitored = EXISTS (SELECT 1 FROM episodes e WHERE e.item_id = seasons.item_id AND e.season = seasons.number AND e.monitored) WHERE seasons.item_id = sqlc.arg(item_id);
