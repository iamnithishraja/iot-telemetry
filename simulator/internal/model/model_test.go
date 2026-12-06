package model

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

func TestReadingsAreSmooth(t *testing.T) {
	s := NewSensor(12.97, 77.59, rand.New(rand.NewPCG(1, 2)))
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	prevT, prevH := s.Step(start, 5*time.Second)
	for i := 1; i < 24*720; i++ { // a full day at 5 s
		tc, h := s.Step(start.Add(time.Duration(i)*5*time.Second), 5*time.Second)
		if d := math.Abs(tc - prevT); d > 0.3 {
			t.Fatalf("temperature jumped %.2f °C in 5 s at step %d", d, i)
		}
		if d := math.Abs(h - prevH); d > 2 {
			t.Fatalf("humidity jumped %.1f %% in 5 s at step %d", d, i)
		}
		if h < 0 || h > 100 {
			t.Fatalf("humidity %v out of range", h)
		}
		prevT, prevH = tc, h
	}
}

func TestAfternoonIsWarmerAndDrierThanNight(t *testing.T) {
	s := NewSensor(20, 78, rand.New(rand.NewPCG(3, 4)))
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var nightT, nightH, aftT, aftH float64
	var nN, nA int
	for i := 0; i < 24*720; i++ {
		ts := day.Add(time.Duration(i) * 5 * time.Second)
		tc, h := s.Step(ts, 5*time.Second)
		switch hr := SolarHour(ts, 78); {
		case hr >= 2 && hr < 5:
			nightT, nightH, nN = nightT+tc, nightH+h, nN+1
		case hr >= 13 && hr < 16:
			aftT, aftH, nA = aftT+tc, aftH+h, nA+1
		}
	}
	if aftT/float64(nA) <= nightT/float64(nN)+3 {
		t.Fatalf("afternoon %.1f should be several degrees warmer than night %.1f", aftT/float64(nA), nightT/float64(nN))
	}
	if aftH/float64(nA) >= nightH/float64(nN) {
		t.Fatalf("afternoon humidity %.1f should be lower than night %.1f", aftH/float64(nA), nightH/float64(nN))
	}
}

func TestMagnus(t *testing.T) {
	if rh := MagnusRH(20, 20); math.Abs(rh-100) > 1e-9 {
		t.Fatalf("dew point = temperature must be 100%%, got %v", rh)
	}
	if rh := MagnusRH(30, 20); rh < 50 || rh > 60 { // ~55% from psychrometric tables
		t.Fatalf("30 °C with 20 °C dew point should be ~55%%, got %.1f", rh)
	}
}

func TestSolarHour(t *testing.T) {
	noonUTC := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if h := SolarHour(noonUTC, 0); h != 12 {
		t.Fatalf("got %v", h)
	}
	if h := SolarHour(noonUTC, 90); h != 18 {
		t.Fatalf("got %v", h)
	}
	if h := SolarHour(noonUTC, -180); h != 0 {
		t.Fatalf("got %v", h)
	}
}
