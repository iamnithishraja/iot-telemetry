-- Devices: one row per sensor, updated from readings and presence messages.
CREATE EXTENSION IF NOT EXISTS timescaledb;

CREATE TABLE IF NOT EXISTS devices (
    device_id         text PRIMARY KEY,
    latitude          double precision,
    longitude         double precision,
    status            text NOT NULL DEFAULT 'unknown',
    status_changed_at timestamptz,
    first_seen        timestamptz NOT NULL DEFAULT now(),
    last_seen         timestamptz
);

-- Telemetry: append-only time series.
-- The primary key (device_id, ts) does two jobs:
--   1. makes inserts idempotent (QoS 1 redeliveries hit ON CONFLICT DO NOTHING)
--   2. serves "one device, time range, ordered" queries with an index range scan
CREATE TABLE IF NOT EXISTS telemetry (
    ts            timestamptz      NOT NULL,
    device_id     text             NOT NULL REFERENCES devices (device_id),
    temperature_c real             NOT NULL,
    humidity_pct  real             NOT NULL,
    latitude      double precision NOT NULL,
    longitude     double precision NOT NULL,
    seq           bigint,
    sent_at       timestamptz,
    received_at   timestamptz      NOT NULL DEFAULT now(),
    PRIMARY KEY (device_id, ts)
);

-- Daily chunks: a 1-hour query only touches today's chunk.
SELECT create_hypertable('telemetry', by_range('ts', INTERVAL '1 day'), if_not_exists => TRUE);
