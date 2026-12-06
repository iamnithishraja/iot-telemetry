package telemetry

import (
	"strings"
	"testing"
	"time"
)

var fixedNow = time.Date(2026, 12, 1, 9, 15, 5, 0, time.UTC)

func validator() Validator {
	return Validator{MaxPayload: 4096, MaxFutureSkew: 5 * time.Minute, MaxAge: 24 * time.Hour, Now: func() time.Time { return fixedNow }}
}

const good = `{"device_id":"sensor-001","timestamp":"2026-12-01T09:15:00Z","temperature_c":24.6,"humidity_pct":58.2,
"location":{"latitude":12.9716,"longitude":77.5946},"seq":7,"sent_at":"2026-12-01T09:15:00.123Z"}`

func TestParseReadingValid(t *testing.T) {
	r, err := validator().ParseReading("sensor-001", []byte(good))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if r.DeviceID != "sensor-001" || r.TemperatureC != 24.6 || r.HumidityPct != 58.2 {
		t.Fatalf("bad reading: %+v", r)
	}
	if r.Seq == nil || *r.Seq != 7 {
		t.Fatalf("seq not parsed: %v", r.Seq)
	}
	if r.SentAt == nil || r.SentAt.Nanosecond() != 123_000_000 {
		t.Fatalf("sent_at not parsed: %v", r.SentAt)
	}
}

func TestParseReadingRejects(t *testing.T) {
	cases := []struct {
		name, topicID, payload, reason string
	}{
		{"malformed", "sensor-001", `{"device_id":`, "malformed_json"},
		{"trailing garbage", "sensor-001", good + `x`, "malformed_json"},
		{"missing temperature", "sensor-001", strings.Replace(good, `"temperature_c":24.6,`, "", 1), "missing_field"},
		{"missing location", "sensor-001", `{"device_id":"sensor-001","timestamp":"2026-12-01T09:15:00Z","temperature_c":1,"humidity_pct":1}`, "missing_field"},
		{"topic mismatch", "sensor-002", good, "topic_mismatch"},
		{"bad device id", "sensor 001", strings.Replace(good, `"sensor-001"`, `"sensor 001"`, 1), "invalid_device_id"},
		{"humidity over 100", "sensor-001", strings.Replace(good, "58.2", "140", 1), "out_of_range"},
		{"temperature absurd", "sensor-001", strings.Replace(good, "24.6", "400", 1), "out_of_range"},
		{"latitude absurd", "sensor-001", strings.Replace(good, "12.9716", "95", 1), "out_of_range"},
		{"future timestamp", "sensor-001", strings.Replace(good, "2026-12-01T09:15:00Z", "2026-12-01T11:15:00Z", 1), "future_timestamp"},
		{"stale timestamp", "sensor-001", strings.Replace(good, "2026-12-01T09:15:00Z", "2026-11-28T09:15:00Z", 1), "stale_timestamp"},
		{"not a timestamp", "sensor-001", strings.Replace(good, "2026-12-01T09:15:00Z", "yesterday", 1), "invalid_timestamp"},
		{"too large", "sensor-001", `{"pad":"` + strings.Repeat("x", 5000) + `"}`, "payload_too_large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := validator().ParseReading(tc.topicID, []byte(tc.payload))
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := Reason(err); got != tc.reason {
				t.Fatalf("reason = %q, want %q (%v)", got, tc.reason, err)
			}
		})
	}
}

func TestSmallFutureSkewAccepted(t *testing.T) {
	p := strings.Replace(good, "2026-12-01T09:15:00Z", "2026-12-01T09:16:00Z", 1)
	if _, err := validator().ParseReading("sensor-001", []byte(p)); err != nil {
		t.Fatalf("a minute of clock skew should be tolerated: %v", err)
	}
}

func TestTopics(t *testing.T) {
	tp := Topics{Prefix: "iot-assessment/abc"}
	cases := []struct {
		topic string
		kind  Kind
		id    string
	}{
		{"iot-assessment/abc/devices/sensor-001/telemetry", KindTelemetry, "sensor-001"},
		{"iot-assessment/abc/devices/sensor-001/status", KindStatus, "sensor-001"},
		{"iot-assessment/other/devices/sensor-001/telemetry", KindUnknown, ""},
		{"iot-assessment/abc/devices//telemetry", KindUnknown, ""},
		{"iot-assessment/abc/devices/sensor-001/telemetry/extra", KindUnknown, ""},
	}
	for _, c := range cases {
		k, id := tp.Parse(c.topic)
		if k != c.kind || id != c.id {
			t.Errorf("Parse(%q) = %v,%q want %v,%q", c.topic, k, id, c.kind, c.id)
		}
	}
}

func TestParseStatus(t *testing.T) {
	v := validator()
	s, ok, err := v.ParseStatus("sensor-001", []byte(`{"device_id":"sensor-001","status":"offline"}`))
	if err != nil || !ok || s.Status != "offline" {
		t.Fatalf("got %+v %v %v", s, ok, err)
	}
	if _, ok, err := v.ParseStatus("sensor-001", nil); ok || err != nil {
		t.Fatal("empty retained payload should be ignored")
	}
	if _, _, err := v.ParseStatus("sensor-001", []byte(`{"device_id":"sensor-001","status":"rebooting"}`)); err == nil {
		t.Fatal("unknown status should be rejected")
	}
}
