// Command backend ingests MQTT telemetry, stores it in TimescaleDB and streams it to browsers.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"iot-telemetry/backend/internal/alerts"
	"iot-telemetry/backend/internal/api"
	"iot-telemetry/backend/internal/config"
	"iot-telemetry/backend/internal/hub"
	"iot-telemetry/backend/internal/ingest"
	"iot-telemetry/backend/internal/metrics"
	"iot-telemetry/backend/internal/store"
	"iot-telemetry/backend/internal/telemetry"
	"iot-telemetry/backend/internal/writer"
)

func main() {
	// `backend healthcheck` lets the distroless image (no curl, no shell) run its own
	// Docker healthcheck against /readyz.
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel()}))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	m := metrics.New()

	db, err := store.Connect(ctx, cfg.DatabaseURL, log)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	if err := db.Migrate(ctx); err != nil {
		db.Close()
		return fmt.Errorf("migrate: %w", err)
	}

	// Pipeline:  MQTT callback -> ingestCh -> fanout -> (hub, persistCh -> writer -> DB)
	ingestCh := make(chan ingest.Message, 1024)
	persistCh := make(chan ingest.Message, 4096)

	h := hub.New(cfg.ReplayBuffer, m)
	det := alerts.NewDetector(cfg.AlertTempC)
	sub := ingest.New(cfg, ingestCh, log, m)
	w := &writer.Writer{Sink: db, In: persistCh, Size: cfg.BatchSize, Interval: cfg.BatchInterval,
		MaxPending: cfg.MaxPending, Log: log.With("component", "writer"), M: m}
	a := &api.API{Store: db, Hub: h, M: m, Log: log.With("component", "api"), MQTTUp: sub.Connected,
		StaleAfter: cfg.StaleAfter, RollupAfter: 3 * time.Hour}

	writerDone := make(chan struct{})
	go func() { w.Run(); close(writerDone) }()

	fanoutDone := make(chan struct{})
	go func() { fanout(ingestCh, persistCh, h, det, a, m); close(fanoutDone) }()

	// The subscriber gets its own context: on shutdown we stop HTTP first and only
	// then disconnect from MQTT, instead of letting the signal tear everything down at once.
	subCtx, subCancel := context.WithCancel(context.Background())
	defer subCancel()
	subDone := make(chan error, 1)
	go func() { subDone <- sub.Run(subCtx) }()

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           a.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// No WriteTimeout: it would cut SSE streams. The stream handler sets per-write deadlines.
	}
	srv.RegisterOnShutdown(h.Close) // Shutdown() does not interrupt SSE handlers on its own
	srvErr := make(chan error, 1)
	go func() {
		log.Info("http listening", "addr", cfg.HTTPAddr, "topic_prefix", cfg.TopicPrefix, "client_id", cfg.ClientID)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			srvErr <- err
		}
	}()

	var runErr error
	subStopped := false
	select {
	case <-ctx.Done():
		log.Info("shutdown signal received")
	case runErr = <-srvErr:
		log.Error("http server failed", "err", runErr)
	case runErr = <-subDone:
		subStopped = true
		log.Error("mqtt subscriber stopped", "err", runErr)
	}
	stop() // make sure every ctx-bound goroutine sees cancellation

	// Ordered shutdown. Each step only starts once the previous producer has stopped,
	// so nothing is written to a closed channel and no accepted reading is lost.
	sctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownWindow)
	defer cancel()

	log.Info("shutdown 1/5: stopping HTTP and closing SSE streams")
	if err := srv.Shutdown(sctx); err != nil {
		log.Warn("http shutdown", "err", err)
	}
	log.Info("shutdown 2/5: disconnecting from MQTT (broker keeps queuing for our session)")
	subCancel()
	if !subStopped {
		select {
		case <-subDone:
		case <-sctx.Done():
		}
	}
	log.Info("shutdown 3/5: draining ingest channel")
	close(ingestCh)
	<-fanoutDone
	log.Info("shutdown 4/5: flushing last database batch")
	<-writerDone
	log.Info("shutdown 5/5: closing database pool")
	db.Close()
	log.Info("shutdown complete")
	return runErr
}

// telemetryEvent is what the browser receives. The three timestamps let the
// dashboard measure each hop: broker, backend processing and SSE delivery.
type telemetryEvent struct {
	telemetry.Reading
	IngestMicros int64 `json:"ingest_us"`
	BroadcastAt  int64 `json:"broadcast_at"` // unix ms
	ReceivedMs   int64 `json:"received_ms"`  // unix ms
	SentMs       int64 `json:"sent_ms,omitempty"`
}

// fanout is the single consumer of ingestCh. It pushes to browsers first (the
// live path) and then hands the message to the writer (the durable path).
func fanout(in <-chan ingest.Message, out chan<- ingest.Message, h *hub.Hub, det *alerts.Detector, a *api.API, m *metrics.Metrics) {
	defer close(out)
	for msg := range in {
		switch {
		case msg.Reading != nil:
			r := msg.Reading
			ev := telemetryEvent{Reading: *r, IngestMicros: r.IngestTook.Microseconds(), ReceivedMs: r.ReceivedAt.UnixMilli()}
			if r.SentAt != nil {
				ev.SentMs = r.SentAt.UnixMilli()
			}
			ev.BroadcastAt = time.Now().UnixMilli()
			h.Publish("telemetry", "t:"+r.DeviceID, ev)
			if al := det.Check(*r); al != nil {
				m.Alerts.WithLabelValues(al.Kind).Inc()
				a.RecordAlert(*al)
				h.Publish("alert", "", al)
			}
		case msg.Status != nil:
			h.Publish("status", "s:"+msg.Status.DeviceID, msg.Status)
		}
		out <- msg
	}
}

func healthcheck() int {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" || addr[0] == ':' {
		addr = "127.0.0.1" + addr
		if addr == "127.0.0.1" {
			addr += ":8080"
		}
	}
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get("http://" + addr + "/readyz")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

func logLevel() slog.Level {
	if os.Getenv("LOG_LEVEL") == "debug" {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}
