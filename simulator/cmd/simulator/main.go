// Command simulator runs up to five virtual environmental sensors that publish
// telemetry over MQTT every few seconds.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/eclipse/paho.golang/autopaho"
	"github.com/eclipse/paho.golang/autopaho/queue/memory"
	"github.com/eclipse/paho.golang/paho"

	"iot-telemetry/simulator/internal/geo"
	"iot-telemetry/simulator/internal/model"
)

const maxDevices = 5

type config struct {
	mqttURL    *url.URL
	username   string
	password   string
	prefix     string
	count      int
	interval   time.Duration
	bbox       geo.BBox
	region     geo.Polygon
	seed       uint64
	chaos      bool
	chaosRate  float64
	controlAdr string
}

func loadConfig() (config, error) {
	var c config
	ns := strings.TrimSpace(os.Getenv("TOPIC_NAMESPACE"))
	if ns == "" || strings.ContainsAny(ns, "/+#") {
		return c, errors.New("TOPIC_NAMESPACE is required and must not contain / + # (run `make init`)")
	}
	c.prefix = env("TOPIC_ROOT", "iot-assessment") + "/" + ns

	u, err := url.Parse(env("MQTT_URL", "mqtt://broker.emqx.io:1883"))
	if err != nil {
		return c, fmt.Errorf("MQTT_URL: %w", err)
	}
	c.mqttURL = u
	c.username, c.password = env("MQTT_USERNAME", ""), env("MQTT_PASSWORD", "")

	c.count, _ = strconv.Atoi(env("DEVICE_COUNT", "5"))
	if c.count < 1 || c.count > maxDevices {
		return c, fmt.Errorf("DEVICE_COUNT must be between 1 and %d", maxDevices)
	}
	if c.interval, err = time.ParseDuration(env("PUBLISH_INTERVAL", "5s")); err != nil || c.interval < 100*time.Millisecond {
		return c, errors.New("PUBLISH_INTERVAL must be a duration of at least 100ms")
	}
	if c.bbox, err = geo.ParseBBox(env("BBOX", "8.0,68.0,35.5,97.5")); err != nil {
		return c, err
	}
	if r := strings.ToLower(env("REGION", "india")); r != "none" {
		poly, ok := geo.Regions[r]
		if !ok {
			return c, fmt.Errorf("REGION %q unknown (use india or none)", r)
		}
		c.region = poly
	}
	if s := env("SEED", ""); s != "" {
		if c.seed, err = strconv.ParseUint(s, 10, 64); err != nil {
			return c, fmt.Errorf("SEED must be an unsigned integer")
		}
	} else {
		// Stable by default: derived from the namespace, so a restart keeps every
		// sensor at the same place with the same climate (no jumping markers, no
		// false alerts), while two different installs still get different layouts.
		h := fnv.New64a()
		h.Write([]byte(ns))
		c.seed = h.Sum64()
	}
	c.chaos = env("SIM_CHAOS", "false") == "true"
	c.chaosRate, _ = strconv.ParseFloat(env("CHAOS_RATE", "0.15"), 64)
	c.controlAdr = env("CONTROL_ADDR", ":8090")
	return c, nil
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

// Payload is the telemetry message. The first six fields are the required schema;
// seq and sent_at are extras used for gap detection and latency measurement.
type Payload struct {
	DeviceID     string   `json:"device_id"`
	Timestamp    string   `json:"timestamp"`
	TemperatureC float64  `json:"temperature_c"`
	HumidityPct  float64  `json:"humidity_pct"`
	Location     Location `json:"location"`
	Seq          int64    `json:"seq"`
	SentAt       string   `json:"sent_at"`
}

// Location is a fixed GPS position.
type Location struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type statusMsg struct {
	DeviceID string    `json:"device_id"`
	Status   string    `json:"status"`
	Location *Location `json:"location,omitempty"`
}

// device is one virtual sensor. Its weather state survives a power cycle.
type device struct {
	id     string
	loc    Location
	sensor *model.Sensor
	rng    *rand.Rand
	seq    int64

	mu      sync.Mutex
	cancel  context.CancelFunc // stops the current "powered on" run
	cm      *autopaho.ConnectionManager
	running bool
	done    chan struct{}
}

type sim struct {
	cfg     config
	log     *slog.Logger
	devices []*device
	wg      sync.WaitGroup
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := loadConfig()
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s := &sim{cfg: cfg, log: log}
	rng := rand.New(rand.NewPCG(cfg.seed, cfg.seed^0x9e3779b97f4a7c15))
	var taken []geo.Point
	for i := 1; i <= cfg.count; i++ {
		p, err := geo.RandomPoint(rng, cfg.bbox, cfg.region, taken, 3.0)
		if err != nil {
			log.Error("placing sensors", "err", err)
			os.Exit(1)
		}
		taken = append(taken, p)
		drng := rand.New(rand.NewPCG(rng.Uint64(), rng.Uint64()))
		d := &device{
			id:     fmt.Sprintf("sensor-%03d", i),
			loc:    Location{Latitude: p.Lat, Longitude: p.Lon},
			sensor: model.NewSensor(p.Lat, p.Lon, drng),
			rng:    drng,
		}
		s.devices = append(s.devices, d)
		log.Info("sensor placed", "device_id", d.id, "lat", p.Lat, "lon", p.Lon)
	}
	log.Info("simulator starting", "devices", cfg.count, "interval", cfg.interval, "broker", cfg.mqttURL.Host,
		"topic_prefix", cfg.prefix, "chaos", cfg.chaos, "seed", cfg.seed)

	for _, d := range s.devices {
		s.powerOn(ctx, d)
	}
	srv := s.controlServer(ctx)

	<-ctx.Done()
	log.Info("shutting down: publishing offline status and disconnecting")
	_ = srv.Shutdown(context.Background())
	for _, d := range s.devices {
		s.powerOff(d, false)
	}
	s.wg.Wait()
	log.Info("simulator stopped")
}

// powerOn starts the device's publish loop with its own MQTT connection.
func (s *sim) powerOn(parent context.Context, d *device) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.running {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	d.cancel, d.running, d.done = cancel, true, make(chan struct{})
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer close(d.done)
		if err := s.run(ctx, d); err != nil && !errors.Is(err, context.Canceled) {
			s.log.Error("device stopped", "device_id", d.id, "err", err)
		}
	}()
}

// powerOff stops a device. abrupt=true simulates a power cut: the TCP connection is
// dropped without an MQTT DISCONNECT, so the broker publishes the Last Will.
// abrupt=false is a clean shutdown: we publish "offline" ourselves first.
func (s *sim) powerOff(d *device, abrupt bool) {
	d.mu.Lock()
	if !d.running {
		d.mu.Unlock()
		return
	}
	d.running = false
	cm, cancel, done := d.cm, d.cancel, d.done
	d.mu.Unlock()

	if cm != nil {
		if abrupt {
			cm.TerminateConnectionForTest() // drop the socket; no DISCONNECT is sent
		} else {
			ctx, c := context.WithTimeout(context.Background(), 2*time.Second)
			_, _ = cm.Publish(ctx, s.statusPublish(d, "offline"))
			c()
		}
	}
	cancel()
	<-done
}

func (s *sim) topic(d *device, leaf string) string {
	return s.cfg.prefix + "/devices/" + d.id + "/" + leaf
}

func (s *sim) statusPublish(d *device, status string) *paho.Publish {
	b, _ := json.Marshal(statusMsg{DeviceID: d.id, Status: status, Location: &d.loc})
	return &paho.Publish{Topic: s.topic(d, "status"), QoS: 1, Retain: true, Payload: b}
}

func (s *sim) run(ctx context.Context, d *device) error {
	log := s.log.With("device_id", d.id)
	will, _ := json.Marshal(statusMsg{DeviceID: d.id, Status: "offline"})
	connected := make(chan struct{}, 1)

	cm, err := autopaho.NewConnection(ctx, autopaho.ClientConfig{
		ServerUrls:                    []*url.URL{s.cfg.mqttURL},
		KeepAlive:                     10,
		CleanStartOnInitialConnection: true,
		ReconnectBackoff:              autopaho.DefaultExponentialBackoff(),
		ConnectTimeout:                10 * time.Second,
		ConnectUsername:               s.cfg.username,
		ConnectPassword:               []byte(s.cfg.password),
		// Messages published while disconnected wait here and go out on reconnect,
		// with their original timestamps.
		Queue: memory.New(),
		// The broker publishes this (retained) if we vanish without saying goodbye.
		WillMessage: &paho.WillMessage{Topic: s.topic(d, "status"), Payload: will, QoS: 1, Retain: true},
		OnConnectionUp: func(cm *autopaho.ConnectionManager, _ *paho.Connack) {
			log.Info("connected")
			go func() {
				pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				if _, err := cm.Publish(pctx, s.statusPublish(d, "online")); err != nil {
					log.Warn("online status publish failed", "err", err)
				}
			}()
			select {
			case connected <- struct{}{}:
			default:
			}
		},
		OnConnectionDown: func() bool { log.Warn("connection lost, reconnecting"); return true },
		OnConnectError:   func(err error) { log.Warn("connect failed", "err", err) },
		ClientConfig: paho.ClientConfig{
			ClientID: fmt.Sprintf("sim-%s-%s", shortNS(s.cfg.prefix), d.id),
		},
	})
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.cm = cm
	d.mu.Unlock()

	// Random start offset so five sensors don't publish in the same millisecond.
	select {
	case <-time.After(time.Duration(d.rng.Int64N(int64(s.cfg.interval)))):
	case <-ctx.Done():
		return ctx.Err()
	}
	ticker := time.NewTicker(s.cfg.interval)
	defer ticker.Stop()
	last := time.Now()
	for {
		now := time.Now()
		tc, h := d.sensor.Step(now, now.Sub(last))
		last = now
		s.publishReading(ctx, cm, d, now, tc, h, log)
		select {
		case <-ctx.Done():
			<-cm.Done()
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *sim) publishReading(ctx context.Context, cm *autopaho.ConnectionManager, d *device, now time.Time, tc, h float64, log *slog.Logger) {
	d.seq++
	p := Payload{
		DeviceID:     d.id,
		Timestamp:    now.UTC().Format(time.RFC3339),
		TemperatureC: tc,
		HumidityPct:  h,
		Location:     d.loc,
		Seq:          d.seq,
	}
	if s.cfg.chaos && d.rng.Float64() < s.cfg.chaosRate {
		if s.chaos(ctx, cm, d, p, log) {
			return
		}
	}
	s.send(ctx, cm, d, p, log)
}

func (s *sim) send(ctx context.Context, cm *autopaho.ConnectionManager, d *device, p Payload, log *slog.Logger) {
	p.SentAt = time.Now().UTC().Format(time.RFC3339Nano)
	b, _ := json.Marshal(p)
	s.sendRaw(ctx, cm, d, b, log)
}

func (s *sim) sendRaw(ctx context.Context, cm *autopaho.ConnectionManager, d *device, b []byte, log *slog.Logger) {
	err := cm.PublishViaQueue(ctx, &autopaho.QueuePublish{Publish: &paho.Publish{
		Topic: s.topic(d, "telemetry"), QoS: 1, Payload: b,
	}})
	if err != nil && ctx.Err() == nil {
		log.Warn("publish failed", "err", err)
	}
}

// chaos sends one kind of bad or awkward message. It returns true when it replaced
// the normal reading, false when the normal reading should still be sent.
func (s *sim) chaos(ctx context.Context, cm *autopaho.ConnectionManager, d *device, p Payload, log *slog.Logger) bool {
	kinds := []string{"malformed_json", "humidity_out_of_range", "future_timestamp", "topic_mismatch", "duplicate", "late_delivery", "heat_spike", "missing_field"}
	kind := kinds[d.rng.IntN(len(kinds))]
	log.Info("chaos", "kind", kind)
	switch kind {
	case "malformed_json":
		s.sendRaw(ctx, cm, d, []byte(`{"device_id":"`+d.id+`","temperature_c":`), log)
		return false
	case "humidity_out_of_range":
		bad := p
		bad.HumidityPct = 140
		s.send(ctx, cm, d, bad, log)
		return false
	case "future_timestamp":
		bad := p
		bad.Timestamp = time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)
		s.send(ctx, cm, d, bad, log)
		return false
	case "topic_mismatch":
		bad := p
		bad.DeviceID = "sensor-999"
		s.send(ctx, cm, d, bad, log)
		return false
	case "missing_field":
		s.sendRaw(ctx, cm, d, []byte(fmt.Sprintf(`{"device_id":%q,"timestamp":%q,"humidity_pct":50,"location":{"latitude":1,"longitude":1}}`, d.id, p.Timestamp)), log)
		return false
	case "duplicate":
		s.send(ctx, cm, d, p, log)
		s.send(ctx, cm, d, p, log) // same device and timestamp: must be stored once
		return true
	case "late_delivery":
		// Arrives after the next reading: the dashboard must insert it in order.
		go func() {
			select {
			case <-time.After(s.cfg.interval + s.cfg.interval/2):
				s.send(ctx, cm, d, p, log)
			case <-ctx.Done():
			}
		}()
		return true
	case "heat_spike":
		d.sensor.Spike(9+d.rng.Float64()*4, 3) // valid but anomalous: should raise an alert
		return false
	}
	return false
}

func shortNS(prefix string) string {
	ns := prefix[strings.LastIndex(prefix, "/")+1:]
	ns = strings.ReplaceAll(ns, "-", "")
	if len(ns) > 8 {
		ns = ns[:8]
	}
	return ns
}

// controlServer exposes a tiny API for the demo:
//
//	GET  /devices                       list sensors and power state
//	POST /devices/{id}/power?state=off  simulate a power cut (Last Will fires)
//	POST /devices/{id}/power?state=on   power the sensor back on
func (s *sim) controlServer(ctx context.Context) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /devices", func(w http.ResponseWriter, _ *http.Request) {
		type row struct {
			ID  string   `json:"device_id"`
			On  bool     `json:"powered"`
			Loc Location `json:"location"`
			Seq int64    `json:"seq"`
		}
		var out []row
		for _, d := range s.devices {
			d.mu.Lock()
			out = append(out, row{d.id, d.running, d.loc, d.seq})
			d.mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("POST /devices/{id}/power", func(w http.ResponseWriter, r *http.Request) {
		var d *device
		for _, x := range s.devices {
			if x.id == r.PathValue("id") {
				d = x
			}
		}
		if d == nil {
			http.Error(w, "unknown device", http.StatusNotFound)
			return
		}
		switch r.URL.Query().Get("state") {
		case "off":
			s.powerOff(d, true)
			s.log.Info("power cut", "device_id", d.id)
		case "on":
			s.powerOn(ctx, d)
			s.log.Info("power restored", "device_id", d.id)
		default:
			http.Error(w, "state must be on or off", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	srv := &http.Server{Addr: s.cfg.controlAdr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.log.Error("control server", "err", err)
		}
	}()
	return srv
}
