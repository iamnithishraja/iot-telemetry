-- 1-minute rollup for ranges longer than a couple of hours. Real-time mode
-- (materialized_only = false) merges in rows that are not materialised yet.
CREATE MATERIALIZED VIEW IF NOT EXISTS telemetry_1m
WITH (timescaledb.continuous, timescaledb.materialized_only = false) AS
SELECT time_bucket(INTERVAL '1 minute', ts) AS bucket,
       device_id,
       avg(temperature_c)::real AS avg_temperature_c,
       min(temperature_c)       AS min_temperature_c,
       max(temperature_c)       AS max_temperature_c,
       avg(humidity_pct)::real  AS avg_humidity_pct,
       count(*)                 AS samples
FROM telemetry
GROUP BY bucket, device_id
WITH NO DATA;
SELECT add_continuous_aggregate_policy('telemetry_1m',
    start_offset      => INTERVAL '3 hours',
    end_offset        => INTERVAL '1 minute',
    schedule_interval => INTERVAL '1 minute',
    if_not_exists     => TRUE);
