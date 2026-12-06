// Package writer batches validated messages into the database, off the live path.
package writer

import (
	"context"
	"log/slog"
	"time"

	"iot-telemetry/backend/internal/ingest"
	"iot-telemetry/backend/internal/metrics"
	"iot-telemetry/backend/internal/telemetry"
)

// Sink is the subset of the store the writer needs (an interface so tests can fake it).
type Sink interface {
	InsertReadings(ctx context.Context, rs []telemetry.Reading) (int64, error)
	ApplyStatuses(ctx context.Context, sts []telemetry.Status) error
}

// Writer owns one goroutine that flushes a batch when it reaches Size rows or
// every Interval, whichever comes first.
//
// If the database is down, rows stay in memory (up to MaxPending, oldest dropped
// first) and the writer retries with exponential backoff. Each attempt has a short
// timeout, so the input channel keeps draining and the live view never stalls.
type Writer struct {
	Sink       Sink
	In         <-chan ingest.Message
	Size       int
	Interval   time.Duration
	MaxPending int
	Log        *slog.Logger
	M          *metrics.Metrics

	pending  []telemetry.Reading
	statuses map[string]telemetry.Status
	backoff  time.Duration
	retryAt  time.Time
}

// Run consumes In until it is closed, then makes a final best-effort flush.
func (w *Writer) Run() {
	w.statuses = map[string]telemetry.Status{}
	tick := time.NewTicker(w.Interval)
	defer tick.Stop()
	for {
		select {
		case msg, ok := <-w.In:
			if !ok {
				w.drain()
				return
			}
			w.add(msg)
			if len(w.pending) >= w.Size {
				w.flush(false)
			}
		case <-tick.C:
			w.flush(false)
		}
	}
}

func (w *Writer) add(msg ingest.Message) {
	switch {
	case msg.Reading != nil:
		if len(w.pending) >= w.MaxPending {
			// Bounded memory: drop the oldest row and say so in metrics.
			w.pending = w.pending[1:]
			w.M.DBRowsDropped.Inc()
		}
		w.pending = append(w.pending, *msg.Reading)
	case msg.Status != nil:
		w.statuses[msg.Status.DeviceID] = *msg.Status // only the newest presence per device matters
	}
	w.M.DBPendingRows.Set(float64(len(w.pending)))
}

// flush writes pending rows. When force is false it respects the retry backoff.
func (w *Writer) flush(force bool) bool {
	if len(w.pending) == 0 && len(w.statuses) == 0 {
		return true
	}
	if !force && time.Now().Before(w.retryAt) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	start := time.Now()
	n := len(w.pending)
	if n > 0 {
		if _, err := w.Sink.InsertReadings(ctx, w.pending); err != nil {
			w.fail(err, n)
			return false
		}
		w.M.DBRowsWritten.Add(float64(n))
		w.M.DBBatchSeconds.Observe(time.Since(start).Seconds())
		w.pending = w.pending[:0]
	}
	if len(w.statuses) > 0 {
		sts := make([]telemetry.Status, 0, len(w.statuses))
		for _, s := range w.statuses {
			sts = append(sts, s)
		}
		if err := w.Sink.ApplyStatuses(ctx, sts); err != nil {
			w.fail(err, 0)
			return false
		}
		clear(w.statuses)
	}
	if w.backoff > 0 {
		w.Log.Info("database writes recovered")
	}
	w.backoff, w.retryAt = 0, time.Time{}
	w.M.DBPendingRows.Set(0)
	return true
}

func (w *Writer) fail(err error, rows int) {
	w.M.DBWriteErrors.Inc()
	w.backoff = min(max(w.backoff*2, 500*time.Millisecond), 10*time.Second)
	w.retryAt = time.Now().Add(w.backoff)
	w.Log.Warn("batch write failed, will retry", "rows", rows, "pending", len(w.pending), "retry_in", w.backoff, "err", err)
}

// drain is called on shutdown: try a few times, then give up and report what is lost.
func (w *Writer) drain() {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if w.flush(true) {
			w.Log.Info("writer flushed and stopped")
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	w.Log.Error("writer stopped with unsaved rows", "rows", len(w.pending))
}
