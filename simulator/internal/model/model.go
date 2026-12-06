// Package model generates physically plausible ambient temperature and humidity.
//
// Temperature = local base + daily cycle + mean-reverting noise.
//   - base depends on latitude (warmer towards the equator)
//   - the daily cycle peaks mid-afternoon in the sensor's local solar time,
//     which is derived from its longitude
//   - the noise is an Ornstein-Uhlenbeck process: it wanders but is always pulled
//     back, so consecutive readings are close (no random jumps)
//
// Humidity is not random. The model drifts a dew point slowly and derives relative
// humidity from temperature and dew point with the Magnus formula, so humidity falls
// as the afternoon warms up, exactly like real air with constant moisture.
package model

import (
	"math"
	"math/rand/v2"
	"time"
)

// Sensor holds the evolving weather state of one device. Not safe for concurrent use.
type Sensor struct {
	Lat, Lon float64

	base  float64 // mean temperature, °C
	noise float64 // OU deviation from the deterministic curve, °C
	dew   float64 // dew point, °C
	rng   *rand.Rand

	spikeLeft int
	spikeC    float64
}

const (
	dailyAmplitudeC = 4.0
	noiseReversion  = 600.0  // seconds: how fast noise is pulled back to zero
	noiseSigma      = 0.015  // °C per sqrt(second)
	dewReversion    = 1800.0 // seconds
	dewSigma        = 0.01
	dewDepressionC  = 7.0 // typical temperature - dew point gap
)

// NewSensor creates a sensor with a randomised starting state.
func NewSensor(lat, lon float64, rng *rand.Rand) *Sensor {
	base := 31 - (math.Abs(lat)-8)*0.35
	return &Sensor{
		Lat: lat, Lon: lon,
		base:  base,
		noise: rng.NormFloat64() * 0.3,
		dew:   base - dewDepressionC + rng.NormFloat64(),
		rng:   rng,
	}
}

// SolarHour returns local solar time (0-24) at longitude lon.
func SolarHour(t time.Time, lon float64) float64 {
	u := t.UTC()
	h := float64(u.Hour()) + float64(u.Minute())/60 + float64(u.Second())/3600 + lon/15
	return math.Mod(math.Mod(h, 24)+24, 24)
}

// Spike makes the next n readings jump by deltaC (used by chaos mode to trigger alerts).
func (s *Sensor) Spike(deltaC float64, n int) { s.spikeC, s.spikeLeft = deltaC, n }

// Step advances the model by dt and returns the reading at time t.
func (s *Sensor) Step(t time.Time, dt time.Duration) (tempC, humidityPct float64) {
	sec := dt.Seconds()
	diurnal := dailyAmplitudeC * math.Sin(2*math.Pi*(SolarHour(t, s.Lon)-9)/24) // peaks at 15:00

	s.noise += -s.noise*sec/noiseReversion + noiseSigma*math.Sqrt(sec)*s.rng.NormFloat64()
	tempC = s.base + diurnal + s.noise

	s.dew += -(s.dew-(s.base-dewDepressionC))*sec/dewReversion + dewSigma*math.Sqrt(sec)*s.rng.NormFloat64()
	if s.dew > tempC-0.5 { // air cannot be supersaturated
		s.dew = tempC - 0.5
	}
	humidityPct = clamp(MagnusRH(tempC, s.dew), 0, 100)

	if s.spikeLeft > 0 {
		tempC += s.spikeC
		s.spikeLeft--
	}
	return round(tempC, 2), round(humidityPct, 1)
}

// MagnusRH computes relative humidity (%) from air temperature and dew point (°C).
func MagnusRH(tempC, dewC float64) float64 {
	const a, b = 17.625, 243.04
	return 100 * math.Exp(a*dewC/(b+dewC)-a*tempC/(b+tempC))
}

func clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

func round(v float64, places int) float64 {
	p := math.Pow(10, float64(places))
	return math.Round(v*p) / p
}
