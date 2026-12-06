// Package api serves the REST endpoints and the SSE stream.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"iot-telemetry/backend/internal/alerts"
	"iot-telemetry/backend/internal/hub"
	"iot-telemetry/backend/internal/metrics"
	"iot-telemetry/backend/internal/store"
)

// Store is what the API reads from (an interface so handlers are testable).
type Store interface {
	Ping(ctx context.Context) error
	ListDevices(ctx context.Context) ([]store.Device, error)
	GetDevice(ctx context.Context, id string) (store.Device, error)
	Window(ctx context.Context, id string, from, to time.Time, rollupAfter time.Duration) ([]store.Point, string, error)
}

// API wires handlers to their dependencies.
type API struct {
	Store       Store
	Hub         *hub.Hub
	M           *metrics.Metrics
	Log         *slog.Logger
	MQTTUp      func() bool
	StaleAfter  time.Duration
	RollupAfter time.Duration

	alertsMu sync.Mutex
	alerts   []alerts.Alert
}

// RecordAlert keeps the last 50 alerts for GET /api/alerts.
func (a *API) RecordAlert(al alerts.Alert) {
	a.alertsMu.Lock()
	defer a.alertsMu.Unlock()
	a.alerts = append(a.alerts, al)
	if len(a.alerts) > 50 {
		a.alerts = a.alerts[len(a.alerts)-50:]
	}
}

// Handler returns the router.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/devices", a.listDevices)
	mux.HandleFunc("GET /api/devices/{id}", a.getDevice)
	mux.HandleFunc("GET /api/devices/{id}/telemetry", a.telemetry)
	mux.HandleFunc("GET /api/alerts", a.listAlerts)
	mux.HandleFunc("GET /api/stream", a.stream)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /readyz", a.ready)
	mux.Handle("GET /metrics", promhttp.HandlerFor(a.M.Registry, promhttp.HandlerOpts{}))
	return a.logRequests(mux)
}

func (a *API) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		if r.URL.Path != "/healthz" && r.URL.Path != "/readyz" && r.URL.Path != "/metrics" {
			a.Log.Debug("http", "method", r.Method, "path", r.URL.Path, "took", time.Since(start))
		}
	})
}

// deviceView adds the derived "stale" state: online per the broker, but silent too long.
type deviceView struct {
	store.Device
	Stale bool `json:"stale"`
}

func (a *API) view(d store.Device) deviceView {
	stale := d.LastSeen == nil || time.Since(*d.LastSeen) > a.StaleAfter
	return deviceView{Device: d, Stale: stale}
}

func (a *API) listDevices(w http.ResponseWriter, r *http.Request) {
	ds, err := a.Store.ListDevices(r.Context())
	if err != nil {
		a.fail(w, err)
		return
	}
	out := make([]deviceView, len(ds))
	for i, d := range ds {
		out[i] = a.view(d)
	}
	writeJSON(w, 200, map[string]any{"devices": out, "server_time": time.Now().UTC()})
}

func (a *API) getDevice(w http.ResponseWriter, r *http.Request) {
	d, err := a.Store.GetDevice(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, 404, map[string]string{"error": "device not found"})
		return
	}
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, a.view(d))
}

const maxRange = 7 * 24 * time.Hour

// telemetry serves ?window=1h (rolling, default) or ?from=&to= (RFC 3339).
func (a *API) telemetry(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	q := r.URL.Query()
	to := time.Now().UTC()
	var from time.Time
	if q.Get("from") != "" {
		var err error
		if from, err = time.Parse(time.RFC3339, q.Get("from")); err != nil {
			writeJSON(w, 400, map[string]string{"error": "from must be RFC 3339"})
			return
		}
		if q.Get("to") != "" {
			if to, err = time.Parse(time.RFC3339, q.Get("to")); err != nil {
				writeJSON(w, 400, map[string]string{"error": "to must be RFC 3339"})
				return
			}
		}
	} else {
		win := time.Hour
		if s := q.Get("window"); s != "" {
			d, err := time.ParseDuration(s)
			if err != nil || d <= 0 {
				writeJSON(w, 400, map[string]string{"error": "window must be a positive duration like 1h or 15m"})
				return
			}
			win = d
		}
		from = to.Add(-win)
	}
	if !from.Before(to) || to.Sub(from) > maxRange {
		writeJSON(w, 400, map[string]string{"error": "range must be positive and at most 7 days"})
		return
	}
	pts, res, err := a.Store.Window(r.Context(), id, from, to, a.RollupAfter)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"device_id": id, "from": from, "to": to, "resolution": res, "points": pts})
}

func (a *API) listAlerts(w http.ResponseWriter, _ *http.Request) {
	a.alertsMu.Lock()
	out := append([]alerts.Alert{}, a.alerts...)
	a.alertsMu.Unlock()
	writeJSON(w, 200, map[string]any{"alerts": out})
}

// ready is used by the compose healthcheck: the backend is only useful when both
// the database and the broker are reachable.
func (a *API) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	dbErr := a.Store.Ping(ctx)
	mqtt := a.MQTTUp()
	body := map[string]any{"database": dbErr == nil, "mqtt": mqtt}
	if dbErr != nil || !mqtt {
		writeJSON(w, 503, body)
		return
	}
	writeJSON(w, 200, body)
}

// stream is the SSE endpoint.
func (a *API) stream(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no") // tell nginx not to buffer this response

	// Browsers send Last-Event-ID automatically when EventSource reconnects by itself.
	// When our client code has to create a new EventSource (after an HTTP error), it
	// passes the id as a query parameter instead, because it cannot set headers.
	last := r.Header.Get("Last-Event-ID")
	if last == "" {
		last = r.URL.Query().Get("lastEventId")
	}
	c, backlog, reset := a.Hub.Subscribe(last)
	defer a.Hub.Unsubscribe(c)

	write := func(id, typ string, data []byte) error {
		// A per-write deadline cuts off clients whose TCP window is full instead of
		// letting them pin a goroutine forever. (The server has no global WriteTimeout,
		// which would kill every long-lived stream.)
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if id != "" {
			if _, err := w.Write([]byte("id: " + id + "\n")); err != nil {
				return err
			}
		}
		if _, err := w.Write([]byte("event: " + typ + "\ndata: ")); err != nil {
			return err
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
		_, err := w.Write([]byte("\n\n"))
		return err
	}
	hello := func(typ string) error {
		b, _ := json.Marshal(map[string]any{"server_time": time.Now().UnixMilli(), "boot": a.Hub.Boot(), "reset": reset, "replayed": len(backlog)})
		return write("", typ, b)
	}

	if _, err := w.Write([]byte("retry: 2000\n\n")); err != nil {
		return
	}
	if err := hello("hello"); err != nil {
		return
	}
	for _, ev := range backlog {
		if write(ev.ID, ev.Type, ev.Data) != nil {
			return
		}
	}
	if rc.Flush() != nil {
		return
	}

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-c.Done():
			// Hub closed (shutdown) or we were too slow; the browser will reconnect and resume.
			return
		case <-c.Notify():
			for _, ev := range c.Drain() {
				if write(ev.ID, ev.Type, ev.Data) != nil {
					return
				}
			}
			if rc.Flush() != nil {
				return
			}
		case <-heartbeat.C:
			// "sync" doubles as a keep-alive for proxies and a clock reference for latency maths.
			reset = false
			if hello("sync") != nil || rc.Flush() != nil {
				return
			}
		}
	}
}

func (a *API) fail(w http.ResponseWriter, err error) {
	a.Log.Error("request failed", "err", err)
	writeJSON(w, 500, map[string]string{"error": "internal error"})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
