// Command outbox-relay runs the Kafka transactional-outbox relay worker. It
// claims PENDING rows from platform.outbox_events with FOR UPDATE SKIP LOCKED,
// publishes them to Kafka keyed by aggregate ID, and records PUBLISHED or
// retry/FAILED outcomes. It is safe to run as multiple replicas.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nusantara-finance/nusantara-finance/internal/eventing"
	"github.com/nusantara-finance/nusantara-finance/internal/identity"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/buildinfo"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/database"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/logger"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/telemetry"
	"github.com/nusantara-finance/nusantara-finance/internal/txengine"
)

func main() {
	os.Exit(run())
}

func run() int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration error:", err)
		return 1
	}
	log, err := logger.New(cfg.App.LogLevel, os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "logger error:", err)
		return 1
	}
	if len(cfg.Outbox.KafkaBrokers) == 0 {
		log.Error().Msg("KAFKA_BROKERS is required for the outbox relay worker")
		return 1
	}

	rootCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	shutdownTelemetry, err := telemetry.Setup(rootCtx, cfg.Observability, buildinfo.Version, cfg.App.Environment, log)
	if err != nil {
		log.Error().Err(err).Msg("outbox relay telemetry initialization failed")
		return 1
	}
	defer func() {
		flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownTelemetry(flushCtx); err != nil {
			log.Error().Err(err).Msg("outbox relay telemetry shutdown failed")
		}
	}()

	startupCtx, cancelStartup := context.WithTimeout(rootCtx, cfg.App.StartupTimeout)
	db, err := database.Open(startupCtx, cfg.Database, log)
	cancelStartup()
	if err != nil {
		log.Error().Err(err).Msg("outbox relay database startup failed")
		return 1
	}
	defer db.Close()

	identityService, err := identity.NewService(db.Pool(), cfg.Identity)
	if err != nil {
		log.Error().Err(err).Msg("outbox relay identity initialization failed")
		return 1
	}
	engine, err := txengine.NewEngine(db.Pool(), identityService)
	if err != nil {
		log.Error().Err(err).Msg("outbox relay engine initialization failed")
		return 1
	}
	var caPEM []byte
	if cfg.Outbox.KafkaTLSCA != "" {
		caPEM, err = os.ReadFile(cfg.Outbox.KafkaTLSCA)
		if err != nil {
			log.Error().Err(err).Str("path", cfg.Outbox.KafkaTLSCA).Msg("outbox relay could not read Kafka TLS CA bundle")
			return 1
		}
	}
	sink, err := eventing.NewKafkaSink(eventing.KafkaConfig{
		Brokers:       cfg.Outbox.KafkaBrokers,
		Topic:         cfg.Outbox.KafkaTopic,
		ClientID:      cfg.Outbox.ClientID,
		TLSEnabled:    cfg.Outbox.KafkaTLS,
		TLSRootCAPEM:  caPEM,
		SASLMechanism: cfg.Outbox.SASLMechanism,
		SASLUsername:  cfg.Outbox.SASLUsername,
		SASLPassword:  cfg.Outbox.SASLPassword,
	})
	if err != nil {
		log.Error().Err(err).Msg("outbox relay kafka initialization failed")
		return 1
	}
	defer sink.Close()

	log.Info().
		Strs("kafka_brokers", cfg.Outbox.KafkaBrokers).
		Str("kafka_topic", cfg.Outbox.KafkaTopic).
		Dur("interval", cfg.Outbox.Interval).
		Int("batch_size", cfg.Outbox.BatchSize).
		Int("max_attempts", cfg.Outbox.MaxAttempts).
		Msg("nusantara finance outbox relay started")

	ticker := time.NewTicker(cfg.Outbox.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-rootCtx.Done():
			log.Info().Msg("nusantara finance outbox relay stopped")
			return 0
		case <-ticker.C:
			batchCtx, cancel := context.WithTimeout(rootCtx, 30*time.Second)
			res, err := engine.PublishPendingOutbox(batchCtx, sink, cfg.Outbox.BatchSize, cfg.Outbox.MaxAttempts)
			cancel()
			if err != nil {
				if rootCtx.Err() != nil {
					log.Info().Msg("nusantara finance outbox relay stopped")
					return 0
				}
				log.Error().Err(err).Msg("outbox relay batch failed")
				continue
			}
			if res.Claimed > 0 {
				log.Info().
					Int("claimed", res.Claimed).
					Int("published", res.Published).
					Int("failed", res.Failed).
					Msg("outbox relay batch processed")
			}
		}
	}
}
