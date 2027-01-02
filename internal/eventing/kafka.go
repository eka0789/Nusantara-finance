// Package eventing contains broker adapters for the transactional outbox.
package eventing

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"
	otelcodes "go.opentelemetry.io/otel/codes"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/telemetry"
	"github.com/nusantara-finance/nusantara-finance/internal/txengine"
)

// KafkaConfig configures the Kafka outbox sink. TLS and SASL are optional for
// local development and required by config validation for production SCRAM.
type KafkaConfig struct {
	Brokers       []string
	Topic         string
	ClientID      string
	TLSEnabled    bool
	TLSRootCAPEM  []byte
	SASLMechanism string
	SASLUsername  string
	SASLPassword  string
}

// KafkaSink publishes outbox events to Kafka using an idempotent producer
// (all in-sync replicas required, retries enabled by default in franz-go).
// Events are keyed by aggregate ID so per-aggregate ordering is preserved.
type KafkaSink struct {
	client *kgo.Client
	topic  string
}

var _ txengine.EventSink = (*KafkaSink)(nil)

// NewKafkaSink creates a producer client. Connections are established lazily
// on the first Publish call, so construction succeeds during broker outages.
func NewKafkaSink(cfg KafkaConfig) (*KafkaSink, error) {
	if len(cfg.Brokers) == 0 {
		return nil, errors.New("at least one Kafka broker is required")
	}
	for _, broker := range cfg.Brokers {
		if strings.TrimSpace(broker) == "" {
			return nil, errors.New("Kafka broker address must not be empty")
		}
	}
	topic := strings.TrimSpace(cfg.Topic)
	if topic == "" {
		return nil, errors.New("Kafka outbox topic is required")
	}
	clientID := strings.TrimSpace(cfg.ClientID)
	if clientID == "" {
		clientID = "nusantara-outbox-relay"
	}
	opts := []kgo.Opt{
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ClientID(clientID),
		kgo.RequiredAcks(kgo.AllISRAcks()),
		kgo.StopProducerOnDataLossDetected(),
		kgo.ProducerBatchCompression(kgo.SnappyCompression()),
	}
	if cfg.TLSEnabled {
		tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if len(cfg.TLSRootCAPEM) > 0 {
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(cfg.TLSRootCAPEM) {
				return nil, errors.New("Kafka TLS CA bundle contains no valid certificates")
			}
			tlsCfg.RootCAs = pool
		}
		opts = append(opts, kgo.DialTLSConfig(tlsCfg))
	}
	switch cfg.SASLMechanism {
	case "":
	case "scram-sha-256":
		opts = append(opts, kgo.SASL(scram.Auth{User: cfg.SASLUsername, Pass: cfg.SASLPassword}.AsSha256Mechanism()))
	case "scram-sha-512":
		opts = append(opts, kgo.SASL(scram.Auth{User: cfg.SASLUsername, Pass: cfg.SASLPassword}.AsSha512Mechanism()))
	case "plain":
		opts = append(opts, kgo.SASL(plain.Auth{User: cfg.SASLUsername, Pass: cfg.SASLPassword}.AsMechanism()))
	default:
		return nil, fmt.Errorf("unsupported Kafka SASL mechanism %q", cfg.SASLMechanism)
	}
	client, err := kgo.NewClient(opts...)
	if err != nil {
		return nil, fmt.Errorf("create Kafka client: %w", err)
	}
	return &KafkaSink{client: client, topic: topic}, nil
}

// Publish writes one outbox event and waits for broker acknowledgement.
func (s *KafkaSink) Publish(ctx context.Context, evt txengine.OutboxEvent) error {
	if len(evt.Payload) == 0 {
		return errors.New("outbox event payload is empty")
	}
	headers := []kgo.RecordHeader{
		{Key: "event-id", Value: []byte(evt.EventID)},
		{Key: "event-type", Value: []byte(evt.EventType)},
		{Key: "aggregate-type", Value: []byte(evt.AggregateType)},
		{Key: "aggregate-id", Value: []byte(evt.AggregateID)},
		{Key: "outbox-id", Value: []byte(strconv.FormatInt(evt.ID, 10))},
	}
	if len(evt.Headers) > 0 {
		headers = append(headers, kgo.RecordHeader{Key: "outbox-headers", Value: evt.Headers})
	}
	ts := evt.CreatedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	// Create a PRODUCER span and propagate W3C trace context through Kafka
	// record headers so downstream consumers can continue the trace.
	publishCtx, span, traceHeaders := telemetry.KafkaPublishSpan(ctx, "nusantara-outbox-relay", s.topic, evt.EventID, evt.EventType)
	defer span.End()
	for key, value := range traceHeaders {
		headers = append(headers, kgo.RecordHeader{Key: key, Value: []byte(value)})
	}
	rec := &kgo.Record{
		Topic:     s.topic,
		Key:       []byte(evt.AggregateID),
		Value:     evt.Payload,
		Headers:   headers,
		Timestamp: ts,
	}
	if err := s.client.ProduceSync(publishCtx, rec).FirstErr(); err != nil {
		span.RecordError(err)
		span.SetStatus(otelcodes.Error, "kafka publish failed")
		return fmt.Errorf("publish outbox event %s to Kafka: %w", evt.EventID, err)
	}
	return nil
}

// Close flushes buffered records and releases broker connections.
func (s *KafkaSink) Close() {
	if s != nil && s.client != nil {
		s.client.Close()
	}
}
