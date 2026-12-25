-- Times are milliseconds since 1970, UTC.

CREATE TABLE IF NOT EXISTS services (
    id         INTEGER PRIMARY KEY,
    name       TEXT    NOT NULL UNIQUE,
    target     TEXT    NOT NULL,
    max_gap    INTEGER NOT NULL,            -- longer without a check: state unknown
    position   INTEGER NOT NULL,            -- in the configuration, from 1; 0: not in it
    streak     INTEGER NOT NULL DEFAULT 0,  -- failed checks in a row
    bad_since  INTEGER NOT NULL DEFAULT 0   -- first of them
) STRICT;

-- Every check, for the latency charts. Old rows are deleted.
CREATE TABLE IF NOT EXISTS checks (
    service_id INTEGER NOT NULL REFERENCES services (id),
    at         INTEGER NOT NULL,
    status     TEXT    NOT NULL CHECK (status IN ('up', 'down', 'timeout')),
    latency    INTEGER NOT NULL,
    code       INTEGER NOT NULL,            -- HTTP status, 0 if there was none
    error      TEXT    NOT NULL,
    PRIMARY KEY (service_id, at)
) STRICT, WITHOUT ROWID;

-- Time without gaps in one state. Uptime is computed from these.
CREATE TABLE IF NOT EXISTS spans (
    id         INTEGER PRIMARY KEY,
    service_id INTEGER NOT NULL REFERENCES services (id),
    up         INTEGER NOT NULL,
    started_at INTEGER NOT NULL,
    ended_at   INTEGER NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS spans_by_end ON spans (service_id, ended_at);

CREATE TABLE IF NOT EXISTS incidents (
    id          INTEGER PRIMARY KEY,
    service_id  INTEGER NOT NULL REFERENCES services (id),
    started_at  INTEGER NOT NULL,           -- first failed check
    resolved_at INTEGER,
    cause       TEXT    NOT NULL,
    ending      TEXT    NOT NULL DEFAULT '' -- 'recovered' or 'unmonitored'
) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS one_open_incident ON incidents (service_id) WHERE resolved_at IS NULL;
CREATE INDEX IF NOT EXISTS incidents_by_start ON incidents (started_at);

-- Outbox: written together with the incident, delivered by the courier.
CREATE TABLE IF NOT EXISTS alerts (
    id          INTEGER PRIMARY KEY,
    incident_id INTEGER NOT NULL REFERENCES incidents (id),
    channel     TEXT    NOT NULL,
    kind        TEXT    NOT NULL CHECK (kind IN ('down', 'up')),
    due_at      INTEGER,                    -- NULL: not to be tried again
    attempts    INTEGER NOT NULL DEFAULT 0,
    sent_at     INTEGER,
    error       TEXT    NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX IF NOT EXISTS alerts_waiting ON alerts (channel, due_at) WHERE sent_at IS NULL;
