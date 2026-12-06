# IoT Telemetry & Live Monitoring System

An end-to-end IoT platform that ingests, stores and visualises live environmental sensor data.

- A **device simulator** runs up to five virtual sensors. Each one publishes temperature and humidity over MQTT every 5 seconds.
- A **Go backend** validates every reading, pushes it to browsers in real time and stores it in TimescaleDB.
- A **React dashboard** shows every sensor on a live map with a temperature/humidity bubble that updates as readings arrive. Click a sensor to open a live chart of its last hour.

Everything runs in Docker with one command.

---

## Contents

1. [What it does](#what-it-does)
2. [Technologies used](#technologies-used)
3. [Architecture](#architecture)
4. [How it works](#how-it-works)
5. [Running it](#running-it)
6. [Using it](#using-it)
7. [API reference](#api-reference)
8. [Configuration](#configuration)
9. [Design decisions](#design-decisions)
10. [Failure handling](#failure-handling)
11. [Performance](#performance)
12. [Testing](#testing)
13. [Project structure](#project-structure)
14. [Troubleshooting](#troubleshooting)

---

## What it does

| Feature | Details |
|---|---|
| Multi-sensor simulator | 1–5 sensors (`sensor-001` … `sensor-005`), each with its own MQTT connection, publishing every 5 s |
| Realistic data | Temperature follows a daily cycle with smooth noise; humidity is derived from temperature and dew point, so it drops in the afternoon like real air |
| Geolocation | Each sensor gets a random fixed GPS point inside a configurable bounding box, kept on land inside India by default |
| MQTT ingestion | Namespaced topics, strict validation, automatic reconnect, persistent session (no data lost while the backend restarts) |
| Storage | TimescaleDB hypertable indexed for "last hour of one sensor", with compression, 7-day retention and a 1-minute rollup |
| Live updates | Server-Sent Events with resume: a browser that reconnects gets exactly the events it missed |
| Live map | MapLibre map with a bubble per sensor showing current temperature and humidity; no marker flicker |
| 1-hour chart | Click a sensor to open a drawer with a live, sliding 1-hour temperature chart (humidity optional) |
| Sensor presence | Each sensor has an MQTT Last Will; a sensor that loses power turns grey on the map within about a second |
| Alerts | Over-temperature and sudden-spike detection (rolling z-score), shown on the map and in an alert feed |
| Latency display | The top bar shows live latency for each hop: broker, backend, SSE push and end-to-end (p50 / p95) |
| Fault injection | Chaos mode sends malformed, out-of-range, spoofed, duplicate, late and spiking messages to prove the system handles them |
| Operability | Health and readiness endpoints, Prometheus metrics, ordered graceful shutdown, healthcheck-driven startup |

---

## Technologies used

| Layer | Technology | Why |
|---|---|---|
| Simulator | **Go 1.27**, `eclipse/paho.golang` (MQTT v5, `autopaho`) | Goroutine per sensor; auto-reconnect and an offline publish queue built in |
| Messaging | **MQTT v5**, QoS 1 | Public broker `broker.emqx.io` by default; **Eclipse Mosquitto 2.0** for local runs |
| Backend | **Go 1.27** standard library HTTP server (`net/http`), `log/slog` | No framework needed; method-based routing and structured logs are built in |
| Database driver | **pgx v5** with `pgxpool` | Fast native PostgreSQL driver with batching and array parameters |
| Database | **PostgreSQL 17 + TimescaleDB 2.32** | Time-series features (chunks, compression, retention, continuous aggregates) on plain SQL |
| Metrics | **Prometheus** `client_golang` | `/metrics` endpoint with ingestion, database and SSE counters |
| Frontend | **React 19**, **TypeScript 5.8**, **Vite 6** | Typed components, fast builds and hot reload |
| Map | **MapLibre GL 5** with free CARTO vector tiles | Open source, WebGL-rendered, no API key |
| Chart | **uPlot** | Very fast time-series chart; handles live updates smoothly |
| State | **Zustand 5** (live data), **TanStack Query 5** (REST fetching) | Small store with per-field subscriptions; caching and refetching for history |
| Web server | **nginx 1.29** | Serves the React build and proxies `/api` on the same origin (no CORS) |
| Containers | **Docker**, **Docker Compose**, multi-stage builds, distroless runtime images | Small, non-root images; healthchecks drive start order |
| Tests | Go `testing` with `-race`, **Vitest**, **Puppeteer** | Unit tests, race detection and a real-browser end-to-end test |

---

## Architecture

```
                 ┌──────────────────────────── Docker Compose ────────────────────────────┐
                 │                                                                         │
 ┌───────────────┴──┐   MQTT QoS 1          ┌──────────────┐                               │
 │    Simulator     │  telemetry / 5 s      │              │                               │
 │  (Go, 5 sensors, │ ────────────────────▶ │  MQTT broker │                               │
 │  1 MQTT client   │  retained status +    │  EMQX public │                               │
 │  each)           │  Last Will            │  or Mosquitto│                               │
 └──────────────────┘                       └──────┬───────┘                               │
                 │                                 │ subscribe (persistent session)        │
                 │                                 ▼                                       │
                 │   ┌───────────────────────── Backend (Go) ────────────────────────┐     │
                 │   │                                                               │     │
                 │   │  MQTT callback ──▶ ingest channel ──▶ fan-out ──┬──▶ SSE hub ──┼──┐  │
                 │   │  (validate)          (buffer 1024)              │   (resume    │  │  │
                 │   │                                                 │    buffer)   │  │  │
                 │   │                                                 ├──▶ alerts ───┤  │  │
                 │   │                                                 └──▶ batch ────┼┐ │  │
                 │   │  REST API ◀──────────────────────────────────────┐  writer     ││ │  │
                 │   └──────────────────────────────────────────────────┼─────────────┘│ │  │
                 │                                                      │ query        │ │  │
                 │                                   ┌──────────────────┴───┐  insert  │ │  │
                 │                                   │  TimescaleDB         │◀─────────┘ │  │
                 │                                   │  (PostgreSQL 17)     │            │  │
                 │                                   └──────────────────────┘            │  │
                 │   ┌────────── Web (nginx) ──────────┐                                 │  │
                 │   │  React app  ·  /api proxy  ◀────┼──── SSE + REST ─────────────────┘  │
                 │   └─────────────────┬───────────────┘                                    │
                 └─────────────────────┼────────────────────────────────────────────────────┘
                                       ▼
                              Browser  http://localhost:8080
```

The same flow as a diagram (renders on GitHub):

```mermaid
flowchart LR
  S[Simulator<br/>5 sensors] -- "MQTT QoS 1<br/>telemetry + status" --> B[(MQTT broker)]
  B -- "persistent session" --> V[Validate]
  subgraph Backend [Go backend]
    V --> I[[ingest channel]] --> F[Fan-out]
    F --> H[SSE hub]
    F --> A[Alert detector] --> H
    F --> W[Batch writer]
    R[REST API]
  end
  W -- "batched insert" --> D[(TimescaleDB)]
  R -- "1-hour query" --> D
  H -- "Server-Sent Events" --> N[nginx]
  R --> N
  N --> U[React dashboard]
```

### Services

| Service | Image | Port (host) | Role |
|---|---|---|---|
| `simulator` | built from `simulator/` (distroless, 16 MB) | 8090 | Virtual sensors + demo control API |
| `backend` | built from `backend/` (distroless, 25 MB) | 8081 | MQTT ingestion, validation, SSE, REST, metrics |
| `timescaledb` | `timescale/timescaledb:2.32.2-pg17` | 55432 | Telemetry storage |
| `web` | built from `web/` (nginx) | **8080** | Dashboard + API proxy |
| `mosquitto` | `eclipse-mosquitto:2.0.22` | 1883 | Optional local broker (`make up-local`) |

### MQTT topics

Public brokers are shared worldwide, so every topic is namespaced with a UUID that `make init` generates:

```
iot-assessment/<namespace>/devices/<device-id>/telemetry   QoS 1, every 5 s
iot-assessment/<namespace>/devices/<device-id>/status      QoS 1, retained: "online" on connect, Last Will "offline"
```

The backend subscribes to `iot-assessment/<namespace>/devices/+/telemetry` and `…/+/status`.

### Telemetry payload

```json
{
  "device_id": "sensor-001",
  "timestamp": "2026-12-01T09:15:00Z",
  "temperature_c": 24.6,
  "humidity_pct": 58.2,
  "location": { "latitude": 12.9716, "longitude": 77.5946 },
  "seq": 1842,
  "sent_at": "2026-12-01T09:15:00.123Z"
}
```

The first five fields are the required schema. `seq` (a per-sensor counter) exposes dropped messages, and `sent_at` (millisecond precision) is used to measure latency.

---

## How it works

### 1. The simulator generates realistic readings

- **One goroutine and one MQTT connection per sensor.** Each connection registers its own Last Will, so the broker can announce when a single sensor dies.
- **Location.** On start, each sensor picks a random point inside the `BBOX` rectangle. With `REGION=india` the point must also fall inside a coarse outline of India, so no sensor lands in the sea, and sensors are kept at least 3° apart so their bubbles don't overlap. The random seed comes from the topic namespace, so locations stay the same across restarts.
- **Temperature** = a base value from latitude (warmer towards the equator)
  + a daily sine wave that peaks at 15:00 local solar time (worked out from the sensor's longitude)
  + smooth mean-reverting noise (an Ornstein–Uhlenbeck process). Consecutive readings stay close and never jump at random.
- **Humidity** is not random. The model keeps a slowly drifting dew point and calculates relative humidity from temperature and dew point with the Magnus formula. Humidity therefore falls in the afternoon as temperature rises, as it does in real air.
- **Start jitter.** Each sensor waits a random 0–5 s before its first reading, so the five sensors don't publish at the same instant.
- **Offline queue.** If the broker is unreachable, readings are queued and sent on reconnect with their original timestamps.

### 2. The backend validates and fans out

1. **Receive.** The MQTT callback parses and validates the message. It does no I/O, so it takes about 50 µs.
2. **Validate.** The reading is rejected, logged with a reason and counted in metrics if:
   - the payload is malformed, larger than 4 KB or missing a field;
   - the device id is invalid or **doesn't match the id in the topic** (anyone can publish on a public broker);
   - the timestamp is more than 5 minutes in the future or more than 24 hours old;
   - a value is out of range (temperature outside −60…85 °C, humidity outside 0–100 %, impossible coordinates).
3. **Queue.** Valid readings go into a buffered channel. If the channel fills up, the callback waits instead of dropping data. Because QoS 1 messages are only acknowledged after the callback returns, this pushes back on the broker.
4. **Fan out.** A single goroutine takes each reading and:
   - **pushes it to browsers first** through the SSE hub (the live path);
   - runs it through the alert detector;
   - **then** hands it to the batch writer (the durable path).
5. **Store.** The writer flushes every 200 rows or every 500 ms, whichever comes first, in one round trip. Duplicates are ignored. If the database is down, rows are kept in memory (bounded) and retried with backoff, while the live map keeps working.

### 3. The browser receives live updates

- The dashboard opens **one SSE connection** (`/api/stream`). Every event has an id. If the connection drops, the browser reconnects and sends the last id it saw, and the backend replays the events it missed from a buffer of the last 2,048. If the gap can't be replayed (the backend restarted, or the browser was away too long), the backend tells the browser to reload history over REST.
- Events that arrive within one animation frame are applied in **one state update**, so five readings at once cause one render, not five.
- **Map markers are created once.** React renders each bubble into its marker, and a new reading only changes the text. Nothing is removed and re-added, which is why the map doesn't flicker. The map is framed once on load and never re-centred on updates.
- Clicking a sensor opens a drawer:
  1. The last hour is fetched over REST.
  2. Live points are merged in by timestamp, so late or duplicate readings land in the right place.
  3. Points older than 60 minutes are dropped.
  4. The chart's time axis slides every second even when no data arrives, so a silent sensor visibly falls behind.

### 4. Latency is measured, not guessed

Every hop adds a timestamp: the simulator's `sent_at`, the backend's `received_at` and `broadcast_at`, and the browser's receive time. The browser corrects for the difference between its clock and the server's. It keeps the **largest** of recent "server time minus browser time" samples, because network and processing delays can only make a sample smaller (the same idea NTP uses). The top bar shows the median per hop and end-to-end p50/p95.

### 5. Shutdown happens in order

On `SIGTERM` (for example `docker compose stop`), the backend logs five numbered steps:

1. Stop HTTP and close SSE streams.
2. Disconnect from MQTT. The broker keeps the session and queues new messages.
3. Drain the ingest channel.
4. Flush the last database batch.
5. Close the database pool.

No accepted reading is lost on a clean stop.

---

## Running it

### Requirements

- **Docker** with **Docker Compose v2**. On macOS, Docker Desktop, OrbStack or Colima all work.
- Internet access for the public MQTT broker and the map tiles. Without a public broker, use `make up-local`.
- Optional, for development without Docker: Go 1.27+ and Node.js 22+.

### Start everything

```bash
make up
```

This does three things:

1. Creates `.env` from `.env.example` with a fresh, unique topic namespace (first run only).
2. Builds the three images.
3. Starts all services and waits until they're healthy. The order is enforced by healthchecks: TimescaleDB (`pg_isready`), then the backend (`/readyz` = database and MQTT connected), then nginx. The simulator only needs the broker, so it starts independently.

A cold build takes about a minute. Then open **http://localhost:8080**.

Without `make`:

```bash
cp .env.example .env
# set TOPIC_NAMESPACE in .env to any unique value, e.g. the output of `uuidgen`
docker compose up -d --build --wait
```

### Use a local broker instead of the public one

```bash
make up-local     # adds a Mosquitto container and points both services at it
```

### Stop

```bash
make down         # stop containers, keep data
make reset        # stop containers and delete the database
```

### Check it works

```bash
make smoke
```

This checks, against the running stack:
- the backend is ready;
- all sensors are reporting;
- the history API returns data;
- live events arrive over SSE through nginx;
- the dashboard is served;
- the database holds no duplicate rows.

### Development without Docker for the apps

```bash
make dev-db        # only TimescaleDB in Docker
make dev-backend   # Go backend on :8081
make dev-sim       # simulator
make dev-web       # Vite on :5173 with hot reload; proxies /api to :8081
```

---

## Using it

### Dashboard

| Where | What |
|---|---|
| Top bar | Connection state (Live / Reconnecting), how many sensors are reporting, offline count, and live latency per hop |
| Map | One bubble per sensor: temperature (amber) and humidity (blue). The pin pulses on each new reading. Faded = no reading for 20 s. Grey "offline" = the sensor's Last Will arrived. Red pulsing = active alert. |
| Drawer | Click a sensor: current values, time since the last reading, a live 1-hour chart with an optional humidity line, and min / avg / max |
| Alert feed | Recent spike and over-limit alerts (bottom left); click one to open that sensor |
| Deep link | `http://localhost:8080/?device=sensor-003` opens a sensor directly; the URL follows your selection |

### Demo commands

```bash
make kill-sensor ID=sensor-003     # power cut: the broker publishes the Last Will, the marker greys out
make revive-sensor ID=sensor-003   # power back on
make restart-backend               # backend down for 30 s; the broker queues; the chart gap fills on restart
make chaos                         # fault injection: bad JSON, missing fields, humidity 140 %, future
                                   # timestamps, spoofed ids, duplicates, late delivery, heat spikes
make chaos-off                     # back to normal
make explain                       # query plan of the 1-hour chart query
make logs                          # follow all logs
make ps                            # service health
make help                          # list every target
```

---

## API reference

Backend at `http://localhost:8081`. The same `/api` paths are also available through nginx at `http://localhost:8080`.

| Method | Path | Description |
|---|---|---|
| GET | `/api/devices` | All sensors with location, status, `stale` flag and latest reading |
| GET | `/api/devices/{id}` | One sensor |
| GET | `/api/devices/{id}/telemetry?window=1h` | Rolling window (any Go duration, e.g. `15m`, `6h`, up to 7 days) |
| GET | `/api/devices/{id}/telemetry?from=…&to=…` | Fixed range, RFC 3339. Ranges over 3 hours come from the 1-minute rollup. |
| GET | `/api/stream` | Server-Sent Events: `hello`, `telemetry`, `status`, `alert`, `sync` |
| GET | `/api/alerts` | The last 50 alerts |
| GET | `/healthz` | The process is alive |
| GET | `/readyz` | 200 when the database and MQTT are connected, 503 otherwise |
| GET | `/metrics` | Prometheus metrics |

Simulator control at `http://localhost:8090`:

| Method | Path | Description |
|---|---|---|
| GET | `/devices` | Sensors, power state and location |
| POST | `/devices/{id}/power?state=off` | Cut power: drops the connection without a goodbye, so the broker publishes the Last Will |
| POST | `/devices/{id}/power?state=on` | Power back on |

Example stream:

```
event: hello
data: {"server_time":1796579204578,"boot":"mxc4umox","reset":false,"replayed":0}

id: mxc4umox-38
event: telemetry
data: {"device_id":"sensor-004","timestamp":"2026-12-06T17:46:45Z","temperature_c":21.68,"humidity_pct":73.4,
       "location":{...},"seq":7,"sent_ms":1796579205194,"received_ms":1796579206000,"broadcast_at":1796579206000,"ingest_us":29}
```

---

## Configuration

All settings are environment variables in `.env`; `.env.example` has every one with comments. The main ones:

| Variable | Default | Description |
|---|---|---|
| `MQTT_URL` | `mqtt://broker.emqx.io:1883` | Broker. Also works with `test.mosquitto.org`, `broker.hivemq.com`, or `mqtts://…:8883` for TLS |
| `MQTT_USERNAME` / `MQTT_PASSWORD` | empty | For brokers that need credentials |
| `TOPIC_NAMESPACE` | generated by `make init` | Unique topic namespace (required) |
| `DEVICE_COUNT` | `5` | Number of sensors, 1–5 |
| `PUBLISH_INTERVAL` | `5s` | Time between readings |
| `BBOX` | `8.0,68.0,35.5,97.5` | Placement area: `minLat,minLon,maxLat,maxLon` |
| `REGION` | `india` | `india` keeps sensors on land inside the outline; `none` uses the whole box |
| `SEED` | derived from the namespace | Set a number to choose a different sensor layout |
| `SIM_CHAOS` / `CHAOS_RATE` | `false` / `0.15` | Fault injection and how often it happens |
| `DB_BATCH_SIZE` / `DB_BATCH_INTERVAL` | `200` / `500ms` | When the writer flushes |
| `MQTT_SESSION_EXPIRY` | `1h` | How long the broker queues messages while the backend is down |
| `ALERT_TEMP_C` | `45` | Over-temperature alert threshold |
| `WEB_PORT` / `BACKEND_PORT` / `DB_PORT` / `SIM_CONTROL_PORT` | `8080` / `8081` / `55432` / `8090` | Host ports |

---

## Design decisions

### Server-Sent Events instead of WebSocket
Data only flows from server to browser. SSE reconnects automatically and sends the last event id, so with a replay buffer on the server a dropped connection leaves no gap. That takes about 30 lines of client code. It works through ordinary HTTP proxies and needed only `proxy_buffering off` in nginx. WebSocket would be the right choice if the dashboard had to send commands to devices.

### TimescaleDB
The main query is "the last hour of one sensor, ordered by time". Telemetry is stored in a hypertable split into daily chunks, so that query only touches today's chunk. The primary key `(device_id, ts)` does two jobs: it serves the query as an index range scan (0.09 ms), and it makes inserts idempotent, so duplicate MQTT deliveries are ignored with `ON CONFLICT DO NOTHING`. Chunks older than a day are compressed, data older than 7 days is dropped, and a continuous aggregate pre-computes 1-minute averages for longer ranges.

### Push to browsers before writing to the database
Writing each reading before broadcasting it would put the database on the live path. Instead, browsers get the reading first and the database receives it in batches a moment later. Live latency doesn't depend on the database, and a database outage doesn't freeze the map. The trade-off: a page refreshed within about half a second of a reading may not see it in the history fetch, but the live stream delivers it anyway.

### Persistent MQTT session
The backend connects with a fixed client id, `CleanStart=false` and a 1-hour session expiry. While the backend is down, the broker keeps its subscriptions and queues QoS 1 messages, then delivers them on reconnect. This was tested by stopping the backend for 20–25 seconds: no reading was lost, in the database or in the browser.

### One MQTT connection and Last Will per sensor
A shared connection would make all sensors appear and disappear together. With one connection each, the broker publishes a sensor's retained "offline" message the moment that sensor's connection dies, so the dashboard knows within about a second without polling.

### Bounded, non-blocking fan-out
Each browser has its own event queue. If a browser falls behind, its queue keeps only the newest reading per sensor. If it still can't keep up, it's disconnected and reconnects with resume. One slow tab can never slow down ingestion or other viewers.

---

## Failure handling

| What breaks | What the system does | What you see |
|---|---|---|
| Broker connection drops | Automatic reconnect with exponential backoff; re-subscribes on every connect | `/readyz` returns 503 briefly; no gap |
| Backend restarts | Broker queues messages for the persistent session and replays them; browsers reconnect and reload history | "Reconnecting" in the top bar, then the chart gap fills in |
| Sensor loses power | Broker publishes the sensor's Last Will | Marker turns grey within ~1 s |
| Duplicate message (QoS 1) | Ignored by the primary key; deduplicated in the browser | Nothing |
| Late or out-of-order reading | Inserted in timestamp order | Nothing |
| Malformed or spoofed message | Rejected with a reason | Log line and `iot_messages_rejected_total{reason}` |
| Database down | Writer buffers in memory and retries; live view keeps working | `/readyz` 503; `iot_db_pending_rows` rises |
| Slow browser | Its queue coalesces, then it's disconnected and resumes | Other viewers unaffected |
| nginx returns an error during a restart | The browser's stream is recreated with backoff, carrying the last event id | Reconnects by itself |
| No WebGL in the browser | Map falls back to a tile view | Message + tiles; everything else works |

---

## Performance

Measured on a MacBook (Apple Silicon, Docker via Colima):

| Measurement | Public broker (broker.emqx.io, from India) | Local Mosquitto |
|---|---|---|
| Broker hop (publish → backend) | ~280–320 ms median | ~1 ms |
| Backend validation | 30–170 µs | ~50 µs |
| SSE push (backend → browser) | 1–2 ms | ~1 ms |
| **End-to-end (publish → map bubble)** | **~280–320 ms median** | **2 ms median, 4 ms p95** |
| 1-hour chart query | 0.09 ms (index scan on one chunk) | |
| Image sizes | backend 25 MB, simulator 16 MB | |

On the public broker almost all of the latency is the round trip over the internet to the broker's servers. The system's own share is about 1–2 ms.

---

## Testing

```bash
make test        # Go tests with the race detector, plus frontend unit tests
make smoke       # end-to-end checks against the running stack
cd scripts/e2e && npm install && node restart.mjs   # real-browser zero-loss restart test
```

| Area | What's tested |
|---|---|
| Validation | 13 rejection cases (malformed JSON, trailing garbage, missing fields, topic mismatch, out of range, future and stale timestamps, oversized payload), plus topic parsing and status messages |
| SSE hub | Resume from the last event id, reset after a restart or a gap that's too old, slow-client isolation, shutdown |
| Batch writer | Flush by size, keeping rows through a database outage, the bounded buffer dropping the oldest rows |
| Alerts | Spike detection, cooldown, threshold, no alert before a baseline exists |
| Simulator model | Readings stay smooth over a full simulated day, afternoon warmer and drier than night, Magnus formula, solar time |
| Placement | Cities inside and outside the India outline, sensors kept apart, invalid bounding boxes |
| Frontend | Merging out-of-order, duplicate and expired points; gaps drawn as breaks; latency calculation and percentiles |
| Browser end-to-end | Opens the dashboard, stops the backend for 25 s, restarts it, and asserts the browser reconnects with no gap larger than one interval |

The browser test uses your installed Chrome. Set `CHROME_PATH` if it isn't in the default macOS location.

---

## Project structure

```
.
├── docker-compose.yml        all services, healthchecks, optional local-broker profile
├── .env.example              every setting, documented
├── Makefile                  run, demo, test and development commands
├── simulator/                Go
│   ├── cmd/simulator/        sensors, MQTT clients, chaos mode, control API
│   └── internal/
│       ├── model/            temperature and humidity model
│       └── geo/              bounding box, India outline, placement
├── backend/                  Go
│   ├── cmd/backend/          startup, pipeline wiring, graceful shutdown
│   └── internal/
│       ├── config/           environment configuration
│       ├── telemetry/        payload types, topic parsing, validation
│       ├── ingest/           MQTT subscriber
│       ├── hub/              SSE fan-out with resume buffer
│       ├── writer/           batched, retrying database writer
│       ├── store/            TimescaleDB queries + embedded SQL migrations
│       ├── alerts/           threshold and spike detection
│       ├── api/              REST, SSE and health endpoints
│       └── metrics/          Prometheus instruments
├── web/                      React + TypeScript + Vite
│   ├── src/
│   │   ├── components/       MapView, DeviceMarker, DeviceDrawer, TempChart, StatusBar, AlertFeed
│   │   ├── store.ts          live state (Zustand)
│   │   ├── useTelemetryStream.ts   SSE connection, reconnect, frame batching
│   │   ├── series.ts         rolling 1-hour series logic
│   │   └── latency.ts        per-hop latency maths
│   └── nginx.conf            static files + /api proxy (SSE-safe)
├── deploy/mosquitto.conf     local broker configuration
└── scripts/
    ├── smoke.sh              stack-level checks
    └── e2e/restart.mjs       browser zero-loss restart test
```

---

## Troubleshooting

| Problem | Fix |
|---|---|
| `TOPIC_NAMESPACE is not set` | Run `make init` (or `make up`, which runs it) |
| Backend stays unhealthy | Run `docker compose logs backend`. `/readyz` needs the database **and** the broker. If the public broker is unreachable, use `make up-local`. |
| No sensors on the map | Run `docker compose logs simulator` and check that the simulator and backend share the same `TOPIC_NAMESPACE` and `MQTT_URL` |
| Map area is blank or shows tiles instead | The browser has no WebGL; the tile fallback keeps everything else working |
| Port already in use | Change `WEB_PORT`, `BACKEND_PORT`, `DB_PORT` or `SIM_CONTROL_PORT` in `.env` |
| Start from a clean database | `make reset && make up` |
