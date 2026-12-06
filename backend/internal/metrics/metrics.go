// Package metrics holds the Prometheus instruments exposed on /metrics.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

// Metrics groups all instruments so they can be injected (and replaced in tests).
type Metrics struct {
	Registry *prometheus.Registry

	MessagesReceived *prometheus.CounterVec
	MessagesRejected *prometheus.CounterVec
	IngestSeconds    prometheus.Histogram
	BrokerSeconds    prometheus.Histogram

	MQTTConnected  prometheus.Gauge
	MQTTReconnects prometheus.Counter

	DBBatchSeconds prometheus.Histogram
	DBRowsWritten  prometheus.Counter
	DBWriteErrors  prometheus.Counter
	DBPendingRows  prometheus.Gauge
	DBRowsDropped  prometheus.Counter

	SSEClients        prometheus.Gauge
	SSEEvents         prometheus.Counter
	SSEClientsDropped prometheus.Counter

	Alerts *prometheus.CounterVec
}

// New registers every instrument on a fresh registry.
func New() *Metrics {
	r := prometheus.NewRegistry()
	m := &Metrics{
		Registry:          r,
		MessagesReceived:  prometheus.NewCounterVec(prometheus.CounterOpts{Name: "iot_messages_received_total", Help: "Valid MQTT messages by kind."}, []string{"kind"}),
		MessagesRejected:  prometheus.NewCounterVec(prometheus.CounterOpts{Name: "iot_messages_rejected_total", Help: "Rejected MQTT messages by reason."}, []string{"reason"}),
		IngestSeconds:     prometheus.NewHistogram(prometheus.HistogramOpts{Name: "iot_ingest_seconds", Help: "Time to parse and validate one message.", Buckets: []float64{.00001, .00005, .0001, .0005, .001, .005, .01}}),
		BrokerSeconds:     prometheus.NewHistogram(prometheus.HistogramOpts{Name: "iot_broker_latency_seconds", Help: "sent_at -> received_at.", Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5}}),
		MQTTConnected:     prometheus.NewGauge(prometheus.GaugeOpts{Name: "iot_mqtt_connected", Help: "1 when the MQTT connection is up."}),
		MQTTReconnects:    prometheus.NewCounter(prometheus.CounterOpts{Name: "iot_mqtt_connections_total", Help: "Successful MQTT (re)connections."}),
		DBBatchSeconds:    prometheus.NewHistogram(prometheus.HistogramOpts{Name: "iot_db_batch_seconds", Help: "Duration of one batch insert.", Buckets: prometheus.DefBuckets}),
		DBRowsWritten:     prometheus.NewCounter(prometheus.CounterOpts{Name: "iot_db_rows_written_total", Help: "Telemetry rows sent to the database."}),
		DBWriteErrors:     prometheus.NewCounter(prometheus.CounterOpts{Name: "iot_db_write_errors_total", Help: "Failed batch inserts."}),
		DBPendingRows:     prometheus.NewGauge(prometheus.GaugeOpts{Name: "iot_db_pending_rows", Help: "Rows buffered in memory waiting for the database."}),
		DBRowsDropped:     prometheus.NewCounter(prometheus.CounterOpts{Name: "iot_db_rows_dropped_total", Help: "Rows dropped because the in-memory buffer was full."}),
		SSEClients:        prometheus.NewGauge(prometheus.GaugeOpts{Name: "iot_sse_clients", Help: "Connected SSE clients."}),
		SSEEvents:         prometheus.NewCounter(prometheus.CounterOpts{Name: "iot_sse_events_total", Help: "Events published to the SSE hub."}),
		SSEClientsDropped: prometheus.NewCounter(prometheus.CounterOpts{Name: "iot_sse_clients_dropped_total", Help: "SSE clients disconnected for being too slow."}),
		Alerts:            prometheus.NewCounterVec(prometheus.CounterOpts{Name: "iot_alerts_total", Help: "Temperature alerts by kind."}, []string{"kind"}),
	}
	r.MustRegister(
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.MessagesReceived, m.MessagesRejected, m.IngestSeconds, m.BrokerSeconds,
		m.MQTTConnected, m.MQTTReconnects,
		m.DBBatchSeconds, m.DBRowsWritten, m.DBWriteErrors, m.DBPendingRows, m.DBRowsDropped,
		m.SSEClients, m.SSEEvents, m.SSEClientsDropped, m.Alerts,
	)
	return m
}
