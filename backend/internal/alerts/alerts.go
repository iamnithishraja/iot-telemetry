// Package alerts flags readings that look like equipment trouble.
package alerts

import (
	"math"
	"sync"
	"time"

	"iot-telemetry/backend/internal/telemetry"
)

// Alert is broadcast to the dashboard.
type Alert struct {
	DeviceID     string    `json:"device_id"`
	Kind         string    `json:"kind"` // "threshold" or "anomaly"
	TemperatureC float64   `json:"temperature_c"`
	Baseline     float64   `json:"baseline_c"`
	ZScore       float64   `json:"z_score"`
	Timestamp    time.Time `json:"timestamp"`
	Message      string    `json:"message"`
}

// Detector keeps a rolling window per device and raises two kinds of alerts:
//   - threshold: temperature above an absolute limit (e.g. a telecom shelter overheating)
//   - anomaly:   a sudden jump far outside the device's recent behaviour (rolling z-score)
//
// Each kind has a cooldown per device so one incident is one alert, not a flood.
type Detector struct {
	ThresholdC float64
	Window     int
	MinZ       float64
	MinDeltaC  float64
	Cooldown   time.Duration

	mu    sync.Mutex
	state map[string]*series
}

type series struct {
	vals []float64
	next int
	full bool
	last map[string]time.Time
}

// NewDetector returns a detector with sensible defaults.
func NewDetector(thresholdC float64) *Detector {
	return &Detector{ThresholdC: thresholdC, Window: 60, MinZ: 4, MinDeltaC: 2, Cooldown: time.Minute, state: map[string]*series{}}
}

// Check evaluates one reading. It returns nil when nothing is wrong.
func (d *Detector) Check(r telemetry.Reading) *Alert {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.state[r.DeviceID]
	if s == nil {
		s = &series{vals: make([]float64, d.Window), last: map[string]time.Time{}}
		d.state[r.DeviceID] = s
	}
	mean, std, n := s.stats()

	var a *Alert
	switch {
	case r.TemperatureC >= d.ThresholdC:
		a = &Alert{Kind: "threshold", Message: "temperature above limit"}
	case n >= 20 && std > 0.05:
		z := (r.TemperatureC - mean) / std
		if math.Abs(z) >= d.MinZ && math.Abs(r.TemperatureC-mean) >= d.MinDeltaC {
			a = &Alert{Kind: "anomaly", ZScore: round2(z), Message: "sudden temperature change"}
		}
	}
	// Anomalous values are kept out of the baseline so a spike does not hide the next one.
	if a == nil || a.Kind == "threshold" {
		s.add(r.TemperatureC)
	}
	if a == nil {
		return nil
	}
	if t, ok := s.last[a.Kind]; ok && r.Timestamp.Sub(t) < d.Cooldown {
		return nil
	}
	s.last[a.Kind] = r.Timestamp
	a.DeviceID, a.TemperatureC, a.Baseline, a.Timestamp = r.DeviceID, r.TemperatureC, round2(mean), r.Timestamp
	return a
}

func (s *series) add(v float64) {
	s.vals[s.next] = v
	s.next = (s.next + 1) % len(s.vals)
	if s.next == 0 {
		s.full = true
	}
}

func (s *series) stats() (mean, std float64, n int) {
	n = s.next
	if s.full {
		n = len(s.vals)
	}
	if n == 0 {
		return 0, 0, 0
	}
	for i := 0; i < n; i++ {
		mean += s.vals[i]
	}
	mean /= float64(n)
	for i := 0; i < n; i++ {
		std += (s.vals[i] - mean) * (s.vals[i] - mean)
	}
	return mean, math.Sqrt(std / float64(n)), n
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }
