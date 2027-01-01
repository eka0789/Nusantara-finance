package eventing

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/nusantara-finance/nusantara-finance/internal/txengine"
)

func TestKafkaSinkPublishesKeyedOutboxEvents(t *testing.T) {
	const topic = "nusantara.outbox.v1"
	cluster := kfake.MustCluster(kfake.NumBrokers(1), kfake.SeedTopics(1, topic))
	defer cluster.Close()

	sink, err := NewKafkaSink(KafkaConfig{Brokers: cluster.ListenAddrs(), Topic: topic, ClientID: "relay-test"})
	if err != nil {
		t.Fatalf("NewKafkaSink: %v", err)
	}
	defer sink.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	created := time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC)
	events := []txengine.OutboxEvent{
		{ID: 1, EventID: "evt-1", AggregateType: "transfer", AggregateID: "agg-A", EventType: "transfer.completed", Payload: json.RawMessage(`{"amount":150000}`), Headers: json.RawMessage(`{"trace":"t-1"}`), CreatedAt: created},
		{ID: 2, EventID: "evt-2", AggregateType: "transfer", AggregateID: "agg-A", EventType: "transfer.reversed", Payload: json.RawMessage(`{"amount":150000}`), CreatedAt: created.Add(time.Second)},
	}
	for _, evt := range events {
		if err := sink.Publish(ctx, evt); err != nil {
			t.Fatalf("Publish %s: %v", evt.EventID, err)
		}
	}

	consumer, err := kgo.NewClient(
		kgo.SeedBrokers(cluster.ListenAddrs()...),
		kgo.ConsumeTopics(topic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
	)
	if err != nil {
		t.Fatalf("consumer: %v", err)
	}
	defer consumer.Close()

	got := map[string]*kgo.Record{}
	for len(got) < len(events) {
		fetches := consumer.PollFetches(ctx)
		if errs := fetches.Errors(); len(errs) > 0 {
			t.Fatalf("poll errors: %v", errs)
		}
		fetches.EachRecord(func(r *kgo.Record) {
			for _, h := range r.Headers {
				if h.Key == "event-id" {
					got[string(h.Value)] = r
				}
			}
		})
	}
	for _, evt := range events {
		rec, ok := got[evt.EventID]
		if !ok {
			t.Fatalf("event %s not consumed", evt.EventID)
		}
		if string(rec.Key) != evt.AggregateID {
			t.Fatalf("event %s keyed by %q, want aggregate ID %q", evt.EventID, string(rec.Key), evt.AggregateID)
		}
		if string(rec.Value) != string(evt.Payload) {
			t.Fatalf("event %s payload changed: %s", evt.EventID, string(rec.Value))
		}
		headers := map[string]string{}
		for _, h := range rec.Headers {
			headers[h.Key] = string(h.Value)
		}
		if headers["event-id"] != evt.EventID || headers["event-type"] != evt.EventType || headers["aggregate-id"] != evt.AggregateID || headers["aggregate-type"] != evt.AggregateType {
			t.Fatalf("unexpected headers for %s: %v", evt.EventID, headers)
		}
	}
}

func TestKafkaSinkValidation(t *testing.T) {
	if _, err := NewKafkaSink(KafkaConfig{Topic: "t"}); err == nil {
		t.Fatalf("expected missing brokers error")
	}
	if _, err := NewKafkaSink(KafkaConfig{Brokers: []string{" "}, Topic: "t"}); err == nil {
		t.Fatalf("expected empty broker error")
	}
	if _, err := NewKafkaSink(KafkaConfig{Brokers: []string{"127.0.0.1:9092"}}); err == nil {
		t.Fatalf("expected missing topic error")
	}
	sink := &KafkaSink{}
	if err := sink.Publish(context.Background(), txengine.OutboxEvent{EventID: "e"}); err == nil {
		t.Fatalf("expected empty payload error")
	}
	sink.Close() // must be safe on a zero-value sink
}

func TestKafkaSinkReportsBrokerOutage(t *testing.T) {
	const topic = "nusantara.outbox.v1"
	cluster := kfake.MustCluster(kfake.NumBrokers(1), kfake.SeedTopics(1, topic))
	addrs := cluster.ListenAddrs()
	sink, err := NewKafkaSink(KafkaConfig{Brokers: addrs, Topic: topic})
	if err != nil {
		t.Fatalf("NewKafkaSink: %v", err)
	}
	defer sink.Close()
	cluster.Close() // broker unavailable before first publish

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err = sink.Publish(ctx, txengine.OutboxEvent{EventID: "evt-down", AggregateID: "agg", Payload: json.RawMessage(`{}`)})
	if err == nil {
		t.Fatalf("expected publish failure while broker is down")
	}
}
