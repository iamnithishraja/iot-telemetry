// Package telemetry defines the wire format and the validation rules for sensor messages.
package telemetry

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
)

// Location is a fixed GPS position.
type Location struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// Reading is a validated telemetry sample.
type Reading struct {
	DeviceID     string     `json:"device_id"`
	Timestamp    time.Time  `json:"timestamp"`
	TemperatureC float64    `json:"temperature_c"`
	HumidityPct  float64    `json:"humidity_pct"`
	Location     Location   `json:"location"`
	Seq          *int64     `json:"seq,omitempty"`
	SentAt       *time.Time `json:"sent_at,omitempty"`

	// Set by the backend.
	ReceivedAt time.Time     `json:"received_at"`
	IngestTook time.Duration `json:"-"`
}

// Status is a device presence message (retained "online" or the Last Will "offline").
type Status struct {
	DeviceID string    `json:"device_id"`
	Status   string    `json:"status"`
	Location *Location `json:"location,omitempty"`
	At       time.Time `json:"at"`
}

// Kind of topic a message arrived on.
type Kind int

const (
	KindUnknown Kind = iota
	KindTelemetry
	KindStatus
)

// Topics knows the namespace layout: <prefix>/devices/<device-id>/<telemetry|status>.
type Topics struct{ Prefix string }

// TelemetryFilter is the wildcard the backend subscribes to for readings.
func (t Topics) TelemetryFilter() string { return t.Prefix + "/devices/+/telemetry" }

// StatusFilter is the wildcard the backend subscribes to for presence.
func (t Topics) StatusFilter() string { return t.Prefix + "/devices/+/status" }

// Parse splits a concrete topic into its kind and device id.
func (t Topics) Parse(topic string) (Kind, string) {
	rest, ok := strings.CutPrefix(topic, t.Prefix+"/devices/")
	if !ok {
		return KindUnknown, ""
	}
	id, leaf, ok := strings.Cut(rest, "/")
	if !ok || id == "" || strings.Contains(leaf, "/") {
		return KindUnknown, ""
	}
	switch leaf {
	case "telemetry":
		return KindTelemetry, id
	case "status":
		return KindStatus, id
	}
	return KindUnknown, ""
}

// ValidationError carries a short machine-readable reason (used as a metric label)
// and a human-readable detail (used in logs).
type ValidationError struct {
	Reason string
	Detail string
}

func (e *ValidationError) Error() string { return e.Reason + ": " + e.Detail }

func invalid(reason, format string, args ...any) error {
	return &ValidationError{Reason: reason, Detail: fmt.Sprintf(format, args...)}
}

// Reason extracts the metric label from an error returned by the validator.
func Reason(err error) string {
	var ve *ValidationError
	if errors.As(err, &ve) {
		return ve.Reason
	}
	return "unknown"
}

var deviceIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Validator turns raw MQTT payloads into Readings, rejecting anything suspicious.
type Validator struct {
	MaxPayload    int
	MaxFutureSkew time.Duration
	MaxAge        time.Duration
	Now           func() time.Time
}

// raw mirrors the payload with pointer fields so a missing field is distinguishable from a zero value.
type raw struct {
	DeviceID     *string  `json:"device_id"`
	Timestamp    *string  `json:"timestamp"`
	TemperatureC *float64 `json:"temperature_c"`
	HumidityPct  *float64 `json:"humidity_pct"`
	Location     *struct {
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
	} `json:"location"`
	Seq    *int64  `json:"seq"`
	SentAt *string `json:"sent_at"`
}

// Physical limits of a typical ambient sensor. Anything outside is a fault, not weather.
const (
	minTempC = -60.0
	maxTempC = 85.0
)

// ParseReading validates a telemetry payload received on the topic of topicDeviceID.
func (v Validator) ParseReading(topicDeviceID string, payload []byte) (Reading, error) {
	var r Reading
	if v.MaxPayload > 0 && len(payload) > v.MaxPayload {
		return r, invalid("payload_too_large", "%d bytes > %d", len(payload), v.MaxPayload)
	}
	var in raw
	if err := json.Unmarshal(payload, &in); err != nil {
		return r, invalid("malformed_json", "%v", err)
	}
	switch {
	case in.DeviceID == nil:
		return r, invalid("missing_field", "device_id")
	case in.Timestamp == nil:
		return r, invalid("missing_field", "timestamp")
	case in.TemperatureC == nil:
		return r, invalid("missing_field", "temperature_c")
	case in.HumidityPct == nil:
		return r, invalid("missing_field", "humidity_pct")
	case in.Location == nil || in.Location.Latitude == nil || in.Location.Longitude == nil:
		return r, invalid("missing_field", "location")
	}
	if !deviceIDRe.MatchString(*in.DeviceID) {
		return r, invalid("invalid_device_id", "%q", *in.DeviceID)
	}
	// Anyone can publish on a public broker: the id in the topic must match the payload.
	if *in.DeviceID != topicDeviceID {
		return r, invalid("topic_mismatch", "topic %q, payload %q", topicDeviceID, *in.DeviceID)
	}
	ts, err := time.Parse(time.RFC3339Nano, *in.Timestamp)
	if err != nil {
		return r, invalid("invalid_timestamp", "%q", *in.Timestamp)
	}
	now := v.now()
	if v.MaxFutureSkew > 0 && ts.After(now.Add(v.MaxFutureSkew)) {
		return r, invalid("future_timestamp", "%s is %s ahead", ts.Format(time.RFC3339), ts.Sub(now).Round(time.Second))
	}
	if v.MaxAge > 0 && ts.Before(now.Add(-v.MaxAge)) {
		return r, invalid("stale_timestamp", "%s is older than %s", ts.Format(time.RFC3339), v.MaxAge)
	}
	t, h := *in.TemperatureC, *in.HumidityPct
	lat, lon := *in.Location.Latitude, *in.Location.Longitude
	switch {
	case !finite(t) || t < minTempC || t > maxTempC:
		return r, invalid("out_of_range", "temperature_c %v outside [%v, %v]", t, minTempC, maxTempC)
	case !finite(h) || h < 0 || h > 100:
		return r, invalid("out_of_range", "humidity_pct %v outside [0, 100]", h)
	case !finite(lat) || lat < -90 || lat > 90:
		return r, invalid("out_of_range", "latitude %v", lat)
	case !finite(lon) || lon < -180 || lon > 180:
		return r, invalid("out_of_range", "longitude %v", lon)
	}

	r = Reading{
		DeviceID:     *in.DeviceID,
		Timestamp:    ts.UTC(),
		TemperatureC: t,
		HumidityPct:  h,
		Location:     Location{Latitude: lat, Longitude: lon},
		Seq:          in.Seq,
	}
	if in.SentAt != nil {
		if s, err := time.Parse(time.RFC3339Nano, *in.SentAt); err == nil {
			s = s.UTC()
			r.SentAt = &s
		}
	}
	return r, nil
}

// ParseStatus validates a presence payload. An empty payload (a cleared retained message) returns ok=false.
func (v Validator) ParseStatus(topicDeviceID string, payload []byte) (Status, bool, error) {
	var s Status
	if len(payload) == 0 {
		return s, false, nil
	}
	if v.MaxPayload > 0 && len(payload) > v.MaxPayload {
		return s, false, invalid("payload_too_large", "%d bytes", len(payload))
	}
	var in struct {
		DeviceID string    `json:"device_id"`
		Status   string    `json:"status"`
		Location *Location `json:"location"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return s, false, invalid("malformed_json", "%v", err)
	}
	if in.DeviceID != topicDeviceID {
		return s, false, invalid("topic_mismatch", "topic %q, payload %q", topicDeviceID, in.DeviceID)
	}
	if in.Status != "online" && in.Status != "offline" {
		return s, false, invalid("invalid_status", "%q", in.Status)
	}
	return Status{DeviceID: in.DeviceID, Status: in.Status, Location: in.Location, At: v.now().UTC()}, true, nil
}

func (v Validator) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }
