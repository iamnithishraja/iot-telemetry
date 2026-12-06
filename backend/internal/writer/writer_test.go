package writer

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"iot-telemetry/backend/internal/ingest"
	"iot-telemetry/backend/internal/metrics"
	"iot-telemetry/backend/internal/telemetry"
)

type fakeSink struct {
	mu      sync.Mutex
	fail    bool
	batches [][]telemetry.Reading
}

func (f *fakeSink) InsertReadings(_ context.Context, rs []telemetry.Reading) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return 0, errors.New("db down")
	}
	f.batches = append(f.batches, append([]telemetry.Reading(nil), rs...))
	return int64(len(rs)), nil
}
func (f *fakeSink) ApplyStatuses(context.Context, []telemetry.Status) error { return nil }

func (f *fakeSink) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, b := range f.batches {
		n += len(b)
	}
	return n
}

func newWriter(s Sink, in chan ingest.Message, size int) *Writer {
	return &Writer{Sink: s, In: in, Size: size, Interval: 20 * time.Millisecond, MaxPending: 1000,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), M: metrics.New()}
}

func reading(i int) ingest.Message {
	return ingest.Message{Reading: &telemetry.Reading{DeviceID: "sensor-001", Timestamp: time.Unix(int64(i), 0)}}
}

func TestBatchesBySize(t *testing.T) {
	sink := &fakeSink{}
	in := make(chan ingest.Message)
	w := newWriter(sink, in, 3)
	w.Interval = time.Hour // only size can trigger
	done := make(chan struct{})
	go func() { w.Run(); close(done) }()
	for i := 0; i < 7; i++ {
		in <- reading(i)
	}
	close(in)
	<-done
	if sink.total() != 7 {
		t.Fatalf("wrote %d rows, want 7", sink.total())
	}
	if len(sink.batches[0]) != 3 {
		t.Fatalf("first batch had %d rows, want 3", len(sink.batches[0]))
	}
}

func TestKeepsRowsWhileDatabaseIsDown(t *testing.T) {
	sink := &fakeSink{fail: true}
	in := make(chan ingest.Message, 10)
	w := newWriter(sink, in, 100)
	done := make(chan struct{})
	go func() { w.Run(); close(done) }()
	for i := 0; i < 5; i++ {
		in <- reading(i)
	}
	time.Sleep(100 * time.Millisecond)
	sink.mu.Lock()
	sink.fail = false
	sink.mu.Unlock()
	close(in)
	<-done
	if sink.total() != 5 {
		t.Fatalf("after recovery wrote %d rows, want 5", sink.total())
	}
}

func TestDropsOldestWhenBufferFull(t *testing.T) {
	w := newWriter(&fakeSink{}, nil, 100)
	w.MaxPending = 3
	w.statuses = map[string]telemetry.Status{}
	for i := 0; i < 5; i++ {
		w.add(reading(i))
	}
	if len(w.pending) != 3 || w.pending[0].Timestamp.Unix() != 2 {
		t.Fatalf("pending = %v", w.pending)
	}
}
