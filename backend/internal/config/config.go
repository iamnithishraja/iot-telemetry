// Package config loads backend settings from environment variables.
package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds every tunable of the backend. All values come from the environment
// so the same image runs locally, in compose and against any broker.
type Config struct {
	HTTPAddr    string
	DatabaseURL string

	MQTTURL       *url.URL
	MQTTUsername  string
	MQTTPassword  string
	TopicPrefix   string // e.g. iot-assessment/<uuid>
	ClientID      string
	SessionExpiry time.Duration // how long the broker keeps our session (and queued QoS1 messages) while we are offline

	BatchSize     int
	BatchInterval time.Duration
	MaxPending    int // rows kept in memory while the database is unreachable

	MaxFutureSkew time.Duration // reject readings stamped further in the future than this
	MaxAge        time.Duration // reject readings older than this (avoids writing into compressed chunks)
	MaxPayload    int

	ReplayBuffer   int           // SSE events kept for Last-Event-ID resume
	StaleAfter     time.Duration // device shown as stale when no reading for this long
	AlertTempC     float64       // absolute over-temperature threshold
	ShutdownWindow time.Duration
}

// Load reads the environment and validates required values.
func Load() (Config, error) {
	c := Config{
		HTTPAddr:       env("HTTP_ADDR", ":8080"),
		DatabaseURL:    env("DATABASE_URL", "postgres://iot:iot@localhost:5432/iot?sslmode=disable"),
		MQTTUsername:   env("MQTT_USERNAME", ""),
		MQTTPassword:   env("MQTT_PASSWORD", ""),
		BatchSize:      envInt("DB_BATCH_SIZE", 200),
		BatchInterval:  envDur("DB_BATCH_INTERVAL", 500*time.Millisecond),
		MaxPending:     envInt("DB_MAX_PENDING", 100_000),
		SessionExpiry:  envDur("MQTT_SESSION_EXPIRY", time.Hour),
		MaxFutureSkew:  envDur("MAX_FUTURE_SKEW", 5*time.Minute),
		MaxAge:         envDur("MAX_READING_AGE", 24*time.Hour),
		MaxPayload:     envInt("MAX_PAYLOAD_BYTES", 4096),
		ReplayBuffer:   envInt("SSE_REPLAY_BUFFER", 2048),
		StaleAfter:     envDur("STALE_AFTER", 20*time.Second),
		AlertTempC:     envFloat("ALERT_TEMP_C", 45),
		ShutdownWindow: envDur("SHUTDOWN_TIMEOUT", 15*time.Second),
	}

	ns := strings.TrimSpace(os.Getenv("TOPIC_NAMESPACE"))
	if ns == "" {
		return c, fmt.Errorf("TOPIC_NAMESPACE is required (run `make init` to generate one)")
	}
	if strings.ContainsAny(ns, "/+#") {
		return c, fmt.Errorf("TOPIC_NAMESPACE must not contain '/', '+' or '#'")
	}
	c.TopicPrefix = env("TOPIC_ROOT", "iot-assessment") + "/" + ns

	raw := env("MQTT_URL", "mqtt://broker.emqx.io:1883")
	u, err := url.Parse(raw)
	if err != nil {
		return c, fmt.Errorf("MQTT_URL: %w", err)
	}
	c.MQTTURL = u

	// A stable client id is what makes the persistent session work across restarts.
	// Deriving it from the namespace keeps it unique on a shared public broker.
	c.ClientID = env("MQTT_CLIENT_ID", "backend-"+shortID(ns))

	if c.BatchSize < 1 {
		return c, fmt.Errorf("DB_BATCH_SIZE must be >= 1")
	}
	return c, nil
}

func shortID(ns string) string {
	ns = strings.ReplaceAll(ns, "-", "")
	if len(ns) > 12 {
		return ns[:12]
	}
	return ns
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(env(k, "")); err == nil {
		return v
	}
	return def
}

func envFloat(k string, def float64) float64 {
	if v, err := strconv.ParseFloat(env(k, ""), 64); err == nil {
		return v
	}
	return def
}

func envDur(k string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(env(k, "")); err == nil {
		return v
	}
	return def
}
