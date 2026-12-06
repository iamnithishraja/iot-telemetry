// Package ingest subscribes to the MQTT namespace and turns messages into validated events.
package ingest

import (
	"context"
	"log/slog"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/eclipse/paho.golang/autopaho"
	"github.com/eclipse/paho.golang/paho"

	"iot-telemetry/backend/internal/config"
	"iot-telemetry/backend/internal/metrics"
	"iot-telemetry/backend/internal/telemetry"
)

// Message is either a Reading or a Status; exactly one field is set.
type Message struct {
	Reading *telemetry.Reading
	Status  *telemetry.Status
}

// Subscriber owns the MQTT connection.
type Subscriber struct {
	cfg       config.Config
	topics    telemetry.Topics
	validator telemetry.Validator
	out       chan<- Message
	log       *slog.Logger
	m         *metrics.Metrics
	connected atomic.Bool
	ctx       context.Context
}

// New builds a Subscriber that delivers valid messages to out.
func New(cfg config.Config, out chan<- Message, log *slog.Logger, m *metrics.Metrics) *Subscriber {
	return &Subscriber{
		cfg:    cfg,
		topics: telemetry.Topics{Prefix: cfg.TopicPrefix},
		validator: telemetry.Validator{
			MaxPayload:    cfg.MaxPayload,
			MaxFutureSkew: cfg.MaxFutureSkew,
			MaxAge:        cfg.MaxAge,
		},
		out: out,
		log: log.With("component", "mqtt"),
		m:   m,
	}
}

// Connected reports whether the broker connection is currently up (used by /readyz).
func (s *Subscriber) Connected() bool { return s.connected.Load() }

// Run connects, keeps the connection alive until ctx is cancelled, then disconnects cleanly.
// When Run returns no more messages will be sent to out, so the caller may close it.
func (s *Subscriber) Run(ctx context.Context) error {
	s.ctx = ctx
	cfg := autopaho.ClientConfig{
		ServerUrls: []*url.URL{s.cfg.MQTTURL},
		KeepAlive:  20,
		// Persistent session: the broker keeps our subscriptions and queues QoS 1
		// messages while the backend is down, then replays them on reconnect.
		CleanStartOnInitialConnection: false,
		SessionExpiryInterval:         uint32(s.cfg.SessionExpiry.Seconds()),
		ReconnectBackoff:              autopaho.DefaultExponentialBackoff(),
		ConnectTimeout:                10 * time.Second,
		ConnectUsername:               s.cfg.MQTTUsername,
		ConnectPassword:               []byte(s.cfg.MQTTPassword),
		OnConnectionUp: func(cm *autopaho.ConnectionManager, ack *paho.Connack) {
			s.connected.Store(true)
			s.m.MQTTConnected.Set(1)
			s.m.MQTTReconnects.Inc()
			s.log.Info("connected", "broker", s.cfg.MQTTURL.Host, "session_present", ack.SessionPresent)
			// Always (re)subscribe: if the broker lost our session we would otherwise
			// sit connected but deaf. Must not block, so run it in a goroutine.
			go s.subscribe(cm)
		},
		OnConnectionDown: func() bool {
			s.connected.Store(false)
			s.m.MQTTConnected.Set(0)
			s.log.Warn("connection lost, reconnecting")
			return true
		},
		OnConnectError: func(err error) {
			s.log.Warn("connect attempt failed", "err", err)
		},
		ClientConfig: paho.ClientConfig{
			ClientID:          s.cfg.ClientID,
			OnPublishReceived: []func(paho.PublishReceived) (bool, error){s.onPublish},
			OnClientError:     func(err error) { s.log.Warn("client error", "err", err) },
			OnServerDisconnect: func(d *paho.Disconnect) {
				s.log.Warn("server disconnected us", "reason", d.ReasonCode)
			},
		},
	}

	cm, err := autopaho.NewConnection(ctx, cfg)
	if err != nil {
		return err
	}
	<-ctx.Done()
	// autopaho sends DISCONNECT when its context ends; wait until it has finished
	// so no handler can still be writing to s.out after we return.
	select {
	case <-cm.Done():
	case <-time.After(5 * time.Second):
		s.log.Warn("timed out waiting for MQTT shutdown")
	}
	s.connected.Store(false)
	s.m.MQTTConnected.Set(0)
	s.log.Info("disconnected")
	return nil
}

func (s *Subscriber) subscribe(cm *autopaho.ConnectionManager) {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	_, err := cm.Subscribe(ctx, &paho.Subscribe{Subscriptions: []paho.SubscribeOptions{
		{Topic: s.topics.TelemetryFilter(), QoS: 1},
		{Topic: s.topics.StatusFilter(), QoS: 1},
	}})
	if err != nil {
		s.log.Error("subscribe failed", "err", err)
		return
	}
	s.log.Info("subscribed", "telemetry", s.topics.TelemetryFilter(), "status", s.topics.StatusFilter())
}

// onPublish runs on paho's receive goroutine. It never does I/O: it validates and
// hands the message to a buffered channel. If that channel is full it blocks, which
// pushes back on the broker instead of silently dropping (QoS 1 will not be acked yet).
func (s *Subscriber) onPublish(pr paho.PublishReceived) (bool, error) {
	start := time.Now()
	kind, id := s.topics.Parse(pr.Packet.Topic)

	var msg Message
	switch kind {
	case telemetry.KindTelemetry:
		r, err := s.validator.ParseReading(id, pr.Packet.Payload)
		if err != nil {
			s.reject(pr.Packet.Topic, err)
			return true, nil
		}
		r.ReceivedAt = start.UTC()
		r.IngestTook = time.Since(start)
		s.m.IngestSeconds.Observe(r.IngestTook.Seconds())
		if r.SentAt != nil {
			s.m.BrokerSeconds.Observe(start.Sub(*r.SentAt).Seconds())
		}
		s.m.MessagesReceived.WithLabelValues("telemetry").Inc()
		msg.Reading = &r
	case telemetry.KindStatus:
		st, ok, err := s.validator.ParseStatus(id, pr.Packet.Payload)
		if err != nil {
			s.reject(pr.Packet.Topic, err)
			return true, nil
		}
		if !ok {
			return true, nil
		}
		s.m.MessagesReceived.WithLabelValues("status").Inc()
		msg.Status = &st
	default:
		s.m.MessagesRejected.WithLabelValues("unknown_topic").Inc()
		return true, nil
	}

	select {
	case s.out <- msg:
	case <-s.ctx.Done():
	}
	return true, nil
}

func (s *Subscriber) reject(topic string, err error) {
	reason := telemetry.Reason(err)
	s.m.MessagesRejected.WithLabelValues(reason).Inc()
	s.log.Warn("rejected message", "topic", topic, "reason", reason, "detail", err.Error())
}
