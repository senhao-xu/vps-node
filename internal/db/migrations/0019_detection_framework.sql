CREATE TABLE detection_runs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    server_id    INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    type         TEXT    NOT NULL CHECK (type IN ('ip', 'unlock', 'back_route')),
    params_json  TEXT    NOT NULL DEFAULT '',
    state        TEXT    NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'running', 'completed', 'failed')),
    error        TEXT    NOT NULL DEFAULT '',
    requested_at INTEGER NOT NULL,
    started_at   INTEGER NOT NULL DEFAULT 0,
    finished_at  INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX idx_detection_runs_server ON detection_runs (server_id, type, requested_at DESC);

CREATE UNIQUE INDEX idx_detection_runs_active
    ON detection_runs (server_id, type) WHERE state IN ('pending', 'running');

CREATE TABLE ip_detection_results (
    server_id   INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    source      TEXT    NOT NULL,
    ip_version  TEXT    NOT NULL DEFAULT 'v4',
    ip          TEXT    NOT NULL DEFAULT '',
    asn         TEXT    NOT NULL DEFAULT '',
    as_org      TEXT    NOT NULL DEFAULT '',
    country     TEXT    NOT NULL DEFAULT '',
    city        TEXT    NOT NULL DEFAULT '',
    ip_type     TEXT    NOT NULL DEFAULT '',
    native      TEXT    NOT NULL DEFAULT '',
    latitude    REAL    NOT NULL DEFAULT 0,
    longitude   REAL    NOT NULL DEFAULT 0,
    detected_at INTEGER NOT NULL,
    PRIMARY KEY (server_id, source, ip_version)
);

CREATE TABLE unlock_detection_results (
    server_id   INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    platform    TEXT    NOT NULL,
    status      TEXT    NOT NULL CHECK (status IN ('true', 'false', 'reject', 'unknown')),
    region      TEXT    NOT NULL DEFAULT '',
    detected_at INTEGER NOT NULL,
    PRIMARY KEY (server_id, platform)
);

CREATE TABLE backroute_detection_results (
    server_id   INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    city        TEXT    NOT NULL,
    telecom     TEXT    NOT NULL DEFAULT '',
    unicom      TEXT    NOT NULL DEFAULT '',
    mobile      TEXT    NOT NULL DEFAULT '',
    detected_at INTEGER NOT NULL,
    PRIMARY KEY (server_id, city)
);

CREATE TABLE server_detection_epochs (
    server_id  INTEGER PRIMARY KEY REFERENCES servers (id) ON DELETE CASCADE,
    epoch      INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL
);
