// Package store is the TimescaleDB access layer.
package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"iot-telemetry/backend/internal/telemetry"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// ErrNotFound is returned when a device does not exist.
var ErrNotFound = errors.New("not found")

// Store wraps a pgx connection pool.
type Store struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

// Connect opens the pool, retrying with backoff until the database answers or ctx ends.
// Compose healthchecks make this rare, but the database can also restart under us.
func Connect(ctx context.Context, url string, log *slog.Logger) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	cfg.MaxConns = 10
	cfg.MaxConnIdleTime = 5 * time.Minute
	log = log.With("component", "store")

	delay := 250 * time.Millisecond
	for attempt := 1; ; attempt++ {
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err == nil {
			pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			err = pool.Ping(pctx)
			cancel()
			if err == nil {
				log.Info("database connected", "attempt", attempt)
				return &Store{pool: pool, log: log}, nil
			}
			pool.Close()
		}
		log.Warn("database not ready, retrying", "attempt", attempt, "in", delay, "err", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		delay = min(delay*2, 5*time.Second)
	}
}

// Close releases all connections.
func (s *Store) Close() { s.pool.Close() }

// Ping checks the database is reachable.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Migrate applies embedded migrations in order, once each, under an advisory lock
// so two backend replicas starting together cannot race.
func (s *Store) Migrate(ctx context.Context) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	const lockKey = 724_6011 // arbitrary, constant per application
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, lockKey); err != nil {
		return err
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, lockKey) //nolint:errcheck

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}

	names, err := fs.Glob(migrationFS, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		version := strings.TrimSuffix(strings.TrimPrefix(name, "migrations/"), ".sql")
		var done bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, version).Scan(&done); err != nil {
			return err
		}
		if done {
			continue
		}
		body, err := migrationFS.ReadFile(name)
		if err != nil {
			return err
		}
		// Statements run one by one, outside an explicit transaction: TimescaleDB
		// refuses to create continuous aggregates inside a transaction block.
		for _, stmt := range splitStatements(string(body)) {
			if _, err := conn.Exec(ctx, stmt); err != nil {
				return fmt.Errorf("migration %s: %w\n%s", version, err, stmt)
			}
		}
		if _, err := conn.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, version); err != nil {
			return err
		}
		s.log.Info("migration applied", "version", version)
	}
	return nil
}

// splitStatements splits on semicolons at line ends. Our migrations contain no
// function bodies or string literals with ";\n", so this is sufficient.
func splitStatements(sql string) []string {
	var out []string
	var b strings.Builder
	for _, line := range strings.Split(sql, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "--") || trimmed == "" {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
		if strings.HasSuffix(trimmed, ";") {
			out = append(out, strings.TrimSpace(b.String()))
			b.Reset()
		}
	}
	if s := strings.TrimSpace(b.String()); s != "" {
		out = append(out, s)
	}
	return out
}

// InsertReadings upserts the devices seen in the batch and inserts all readings
// in one round trip. Duplicates (same device and timestamp) are ignored.
func (s *Store) InsertReadings(ctx context.Context, rs []telemetry.Reading) (int64, error) {
	if len(rs) == 0 {
		return 0, nil
	}
	latest := map[string]telemetry.Reading{}
	n := len(rs)
	ts := make([]time.Time, n)
	ids := make([]string, n)
	temps := make([]float32, n)
	hums := make([]float32, n)
	lats := make([]float64, n)
	lons := make([]float64, n)
	seqs := make([]*int64, n)
	sent := make([]*time.Time, n)
	recv := make([]time.Time, n)
	for i, r := range rs {
		ts[i], ids[i] = r.Timestamp, r.DeviceID
		temps[i], hums[i] = float32(r.TemperatureC), float32(r.HumidityPct)
		lats[i], lons[i] = r.Location.Latitude, r.Location.Longitude
		seqs[i], sent[i], recv[i] = r.Seq, r.SentAt, r.ReceivedAt
		if cur, ok := latest[r.DeviceID]; !ok || r.Timestamp.After(cur.Timestamp) {
			latest[r.DeviceID] = r
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	batch := &pgx.Batch{}
	devIDs := make([]string, 0, len(latest))
	for id := range latest {
		devIDs = append(devIDs, id)
	}
	sort.Strings(devIDs) // consistent lock order across concurrent writers
	for _, id := range devIDs {
		r := latest[id]
		batch.Queue(`INSERT INTO devices (device_id, latitude, longitude, last_seen)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (device_id) DO UPDATE SET
				latitude  = EXCLUDED.latitude,
				longitude = EXCLUDED.longitude,
				last_seen = GREATEST(devices.last_seen, EXCLUDED.last_seen)`,
			id, r.Location.Latitude, r.Location.Longitude, r.Timestamp)
	}
	res := batch.Queue(`INSERT INTO telemetry
			(ts, device_id, temperature_c, humidity_pct, latitude, longitude, seq, sent_at, received_at)
		SELECT * FROM unnest($1::timestamptz[], $2::text[], $3::real[], $4::real[],
		                     $5::float8[], $6::float8[], $7::bigint[], $8::timestamptz[], $9::timestamptz[])
		ON CONFLICT (device_id, ts) DO NOTHING`,
		ts, ids, temps, hums, lats, lons, seqs, sent, recv)
	var inserted int64
	res.Exec(func(ct pgconn.CommandTag) error { inserted = ct.RowsAffected(); return nil })

	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return 0, err
	}
	return inserted, tx.Commit(ctx)
}

// ApplyStatuses records presence changes, ignoring ones older than what is stored.
func (s *Store) ApplyStatuses(ctx context.Context, sts []telemetry.Status) error {
	if len(sts) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, st := range sts {
		var lat, lon *float64
		if st.Location != nil {
			lat, lon = &st.Location.Latitude, &st.Location.Longitude
		}
		batch.Queue(`INSERT INTO devices (device_id, status, status_changed_at, latitude, longitude)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (device_id) DO UPDATE SET
				status            = EXCLUDED.status,
				status_changed_at = EXCLUDED.status_changed_at,
				latitude          = COALESCE(EXCLUDED.latitude, devices.latitude),
				longitude         = COALESCE(EXCLUDED.longitude, devices.longitude)
			WHERE devices.status_changed_at IS NULL OR devices.status_changed_at <= EXCLUDED.status_changed_at`,
			st.DeviceID, st.Status, st.At, lat, lon)
	}
	return s.pool.SendBatch(ctx, batch).Close()
}

// Device is the API view of a sensor with its latest reading.
type Device struct {
	DeviceID        string     `json:"device_id"`
	Latitude        *float64   `json:"latitude"`
	Longitude       *float64   `json:"longitude"`
	Status          string     `json:"status"`
	StatusChangedAt *time.Time `json:"status_changed_at,omitempty"`
	FirstSeen       time.Time  `json:"first_seen"`
	LastSeen        *time.Time `json:"last_seen,omitempty"`
	Last            *Point     `json:"last,omitempty"`
}

// Point is one sample in a time series response.
type Point struct {
	TS           time.Time `json:"ts"`
	TemperatureC float32   `json:"temperature_c"`
	HumidityPct  float32   `json:"humidity_pct"`
}

const deviceQuery = `
SELECT d.device_id, d.latitude, d.longitude, d.status, d.status_changed_at, d.first_seen, d.last_seen,
       t.ts, t.temperature_c, t.humidity_pct
FROM devices d
LEFT JOIN LATERAL (
    SELECT ts, temperature_c, humidity_pct FROM telemetry
    WHERE device_id = d.device_id ORDER BY ts DESC LIMIT 1
) t ON true`

// ListDevices returns every known device with its most recent reading.
func (s *Store) ListDevices(ctx context.Context) ([]Device, error) {
	rows, err := s.pool.Query(ctx, deviceQuery+` ORDER BY d.device_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetDevice returns one device or ErrNotFound.
func (s *Store) GetDevice(ctx context.Context, id string) (Device, error) {
	d, err := scanDevice(s.pool.QueryRow(ctx, deviceQuery+` WHERE d.device_id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

func scanDevice(row pgx.Row) (Device, error) {
	var d Device
	var ts *time.Time
	var t, h *float32
	if err := row.Scan(&d.DeviceID, &d.Latitude, &d.Longitude, &d.Status, &d.StatusChangedAt,
		&d.FirstSeen, &d.LastSeen, &ts, &t, &h); err != nil {
		return d, err
	}
	if ts != nil && t != nil && h != nil {
		d.Last = &Point{TS: ts.UTC(), TemperatureC: *t, HumidityPct: *h}
	}
	d.FirstSeen = d.FirstSeen.UTC()
	if d.LastSeen != nil {
		u := d.LastSeen.UTC()
		d.LastSeen = &u
	}
	return d, nil
}

// Window returns one device's samples in [from, to], ordered by time.
// Ranges longer than rollupAfter come from the 1-minute continuous aggregate.
func (s *Store) Window(ctx context.Context, id string, from, to time.Time, rollupAfter time.Duration) ([]Point, string, error) {
	q := `SELECT ts, temperature_c, humidity_pct FROM telemetry
	      WHERE device_id = $1 AND ts >= $2 AND ts <= $3 ORDER BY ts`
	res := "raw"
	if to.Sub(from) > rollupAfter {
		q = `SELECT bucket, avg_temperature_c, avg_humidity_pct FROM telemetry_1m
		     WHERE device_id = $1 AND bucket >= $2 AND bucket <= $3 ORDER BY bucket`
		res = "1m"
	}
	rows, err := s.pool.Query(ctx, q, id, from, to)
	if err != nil {
		return nil, res, err
	}
	pts, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Point, error) {
		var p Point
		err := r.Scan(&p.TS, &p.TemperatureC, &p.HumidityPct)
		p.TS = p.TS.UTC()
		return p, err
	})
	if pts == nil {
		pts = []Point{}
	}
	return pts, res, err
}
