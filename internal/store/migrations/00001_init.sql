-- +goose Up
-- Timestamps are RFC 3339 UTC text. *_json columns hold JSON text.

CREATE TABLE items (
    id                INTEGER PRIMARY KEY,
    kind              TEXT    NOT NULL CHECK (kind IN ('series', 'movie')),
    series_type       TEXT    CHECK ((kind = 'series' AND series_type IN ('standard', 'daily', 'anime'))
                                  OR (kind = 'movie' AND series_type IS NULL)),
    tvdb_id           INTEGER,
    tmdb_id           INTEGER,
    imdb_id           TEXT,
    anidb_id          INTEGER,
    title             TEXT    NOT NULL,
    sort_title        TEXT    NOT NULL,
    year              INTEGER,
    status            TEXT    NOT NULL DEFAULT '',
    monitored         BOOLEAN NOT NULL DEFAULT TRUE,
    profile           TEXT    NOT NULL,
    path              TEXT    NOT NULL UNIQUE,
    added_at          TEXT    NOT NULL,
    added_by          TEXT    NOT NULL,
    last_refreshed_at TEXT,
    metadata_json     TEXT    NOT NULL DEFAULT '{}'
);
CREATE UNIQUE INDEX items_tvdb ON items (tvdb_id) WHERE kind = 'series';
CREATE UNIQUE INDEX items_tmdb ON items (tmdb_id) WHERE kind = 'movie';

CREATE TABLE seasons (
    item_id   INTEGER NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    number    INTEGER NOT NULL CHECK (number >= 0),
    monitored BOOLEAN NOT NULL,
    PRIMARY KEY (item_id, number)
);

CREATE TABLE files (
    id            INTEGER PRIMARY KEY,
    item_id       INTEGER NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    rel_path      TEXT    NOT NULL,
    size          INTEGER NOT NULL,
    quality       TEXT    NOT NULL,
    version       INTEGER NOT NULL DEFAULT 1, -- revision: 2+ for PROPER/REPACK/v2
    real          INTEGER NOT NULL DEFAULT 0,
    release_group TEXT    NOT NULL DEFAULT '',
    cf_score      INTEGER NOT NULL DEFAULT 0,
    release_title TEXT    NOT NULL DEFAULT '',
    parse_json    TEXT    NOT NULL DEFAULT '{}',
    imported_at   TEXT    NOT NULL,
    UNIQUE (item_id, rel_path)
);

-- A multi-episode file is referenced by several episodes.
CREATE TABLE episodes (
    id        INTEGER PRIMARY KEY,
    item_id   INTEGER NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    season    INTEGER NOT NULL,
    number    INTEGER NOT NULL,
    absolute  INTEGER,
    air_date  TEXT,
    air_date_utc TEXT,
    runtime   INTEGER NOT NULL DEFAULT 0,
    title     TEXT    NOT NULL DEFAULT '',
    monitored BOOLEAN NOT NULL,
    file_id   INTEGER REFERENCES files (id) ON DELETE SET NULL,
    -- XEM scene numbering
    scene_season     INTEGER,
    scene_episode    INTEGER,
    scene_absolute   INTEGER,
    unverified_scene BOOLEAN NOT NULL DEFAULT FALSE,
    UNIQUE (item_id, season, number),
    FOREIGN KEY (item_id, season) REFERENCES seasons (item_id, number)
);
CREATE INDEX episodes_file ON episodes (file_id);

CREATE TABLE movie_meta (
    item_id          INTEGER PRIMARY KEY REFERENCES items (id) ON DELETE CASCADE,
    digital_release  TEXT,
    physical_release TEXT,
    cinema_release   TEXT
);

CREATE TABLE downloads (
    id            INTEGER PRIMARY KEY,
    client        TEXT NOT NULL,
    client_id     TEXT NOT NULL,
    release_json  TEXT NOT NULL,
    decision_json TEXT NOT NULL,
    item_id       INTEGER REFERENCES items (id) ON DELETE SET NULL,
    target_json   TEXT NOT NULL,
    state         TEXT NOT NULL CHECK (state IN
                  ('queued', 'downloading', 'completed', 'importing', 'imported', 'failed', 'ignored')),
    grabbed_at    TEXT NOT NULL,
    grabbed_by    TEXT NOT NULL,
    error         TEXT NOT NULL DEFAULT '',
    UNIQUE (client, client_id)
);
CREATE INDEX downloads_state ON downloads (state);

-- No foreign keys: history outlives what it describes.
CREATE TABLE history (
    id         INTEGER PRIMARY KEY,
    at         TEXT    NOT NULL,
    actor      TEXT    NOT NULL,
    actor_name TEXT    NOT NULL DEFAULT '',
    action     TEXT    NOT NULL,
    item_id    INTEGER,
    episode_id INTEGER,
    file_id    INTEGER,
    data_json  TEXT    NOT NULL DEFAULT '{}'
);
CREATE INDEX history_item ON history (item_id, at);
CREATE INDEX history_actor ON history (actor, at);
CREATE INDEX history_action ON history (action, at);

CREATE TABLE blocklist (
    id            INTEGER PRIMARY KEY,
    item_id       INTEGER NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    release_title TEXT    NOT NULL,
    indexer       TEXT    NOT NULL DEFAULT '',
    guid          TEXT    NOT NULL DEFAULT '',
    reason        TEXT    NOT NULL DEFAULT '',
    at            TEXT    NOT NULL,
    actor         TEXT    NOT NULL
);
CREATE INDEX blocklist_item ON blocklist (item_id);

CREATE TABLE metadata_cache (
    key        TEXT PRIMARY KEY,
    fetched_at TEXT NOT NULL,
    body       BLOB NOT NULL
);

-- +goose Down
DROP TABLE metadata_cache;
DROP TABLE blocklist;
DROP TABLE history;
DROP TABLE downloads;
DROP TABLE movie_meta;
DROP TABLE episodes;
DROP TABLE files;
DROP TABLE seasons;
DROP TABLE items;
