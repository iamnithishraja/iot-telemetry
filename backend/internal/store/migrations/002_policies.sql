-- Compress chunks older than a day (segment by device so per-device scans stay cheap)
-- and drop raw data after 7 days.
ALTER TABLE telemetry SET (
    timescaledb.compress,
    timescaledb.compress_segmentby = 'device_id',
    timescaledb.compress_orderby   = 'ts DESC'
);
SELECT add_compression_policy('telemetry', INTERVAL '1 day', if_not_exists => TRUE);
SELECT add_retention_policy('telemetry', INTERVAL '7 days', if_not_exists => TRUE);
