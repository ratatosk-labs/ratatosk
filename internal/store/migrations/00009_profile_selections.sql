-- +goose Up
-- Quality profiles picked on the Profiles page (SPEC M10), used when the config file has no
-- profiles section: a TRaSH profile per library at the TRaSH commit it was adopted at.
CREATE TABLE profile_selections (
    library    TEXT NOT NULL CHECK (library IN ('series', 'anime', 'movie')),
    trash_id   TEXT NOT NULL,
    name       TEXT NOT NULL UNIQUE, -- what items refer to
    ref        TEXT NOT NULL,        -- TRaSH commit
    adopted_at TEXT NOT NULL,
    is_default INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (library, trash_id)
);

-- format scores set on the Profiles page instead of TRaSH's
CREATE TABLE profile_overrides (
    library  TEXT NOT NULL,
    trash_id TEXT NOT NULL,
    format   TEXT NOT NULL, -- custom format trash_id
    score    INTEGER NOT NULL,
    PRIMARY KEY (library, trash_id, format),
    FOREIGN KEY (library, trash_id) REFERENCES profile_selections (library, trash_id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE profile_overrides;
DROP TABLE profile_selections;
