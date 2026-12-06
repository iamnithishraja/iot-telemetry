package alerts

import (
	"math"
	"testing"
	"time"

	"iot-telemetry/backend/internal/telemetry"
)

func at(i int, t float64) telemetry.Reading {
	return telemetry.Reading{DeviceID: "sensor-001", TemperatureC: t, Timestamp: time.Unix(int64(i*5), 0)}
}

func TestAnomalyOnSpike(t *testing.T) {
	d := NewDetector(45)
	for i := 0; i < 40; i++ {
		if a := d.Check(at(i, 25+0.3*math.Sin(float64(i)/3))); a != nil {
			t.Fatalf("normal data raised %+v", a)
		}
	}
	a := d.Check(at(40, 34))
	if a == nil || a.Kind != "anomaly" {
		t.Fatalf("expected anomaly, got %+v", a)
	}
	if again := d.Check(at(41, 35)); again != nil {
		t.Fatalf("cooldown should suppress a second alert, got %+v", again)
	}
}

func TestThreshold(t *testing.T) {
	d := NewDetector(45)
	if a := d.Check(at(0, 46)); a == nil || a.Kind != "threshold" {
		t.Fatalf("expected threshold alert, got %+v", a)
	}
}

func TestNoAlertBeforeBaseline(t *testing.T) {
	d := NewDetector(45)
	for i := 0; i < 5; i++ {
		d.Check(at(i, 25))
	}
	if a := d.Check(at(5, 35)); a != nil {
		t.Fatalf("too little history for a z-score, got %+v", a)
	}
}
