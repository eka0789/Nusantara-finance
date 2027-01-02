// Command api runs the Nusantara Finance HTTP API.
package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nusantara-finance/nusantara-finance/internal/app"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/buildinfo"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/grpcsrv"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/logger"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/server"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/telemetry"
)

func main() {
	// Distroless runtime images have no shell or wget, so the container
	// HEALTHCHECK invokes this binary in healthcheck mode.
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	os.Exit(run())
}

func healthcheck() int {
	port := os.Getenv("HTTP_PORT")
	if port == "" {
		port = "8080"
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/health/live")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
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

	log.Info().
		Str("service", cfg.App.Name).
		Str("environment", cfg.App.Environment).
		Str("version", buildinfo.Version).
		Str("commit", buildinfo.Commit).
		Str("go_version", buildinfo.Current(cfg.App.Name).GoVersion).
		Msg("starting nusantara finance api")

	rootCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	shutdownTelemetry, err := telemetry.Setup(rootCtx, cfg.Observability, buildinfo.Version, cfg.App.Environment, log)
	if err != nil {
		log.Error().Err(err).Msg("telemetry initialization failed")
		return 1
	}
	defer func() {
		flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownTelemetry(flushCtx); err != nil {
			log.Error().Err(err).Msg("telemetry shutdown failed")
		}
	}()

	startupCtx, cancelStartup := context.WithTimeout(rootCtx, cfg.App.StartupTimeout)
	application, err := app.New(startupCtx, cfg, log)
	cancelStartup()
	if err != nil {
		log.Error().Err(err).Msg("application startup failed")
		return 1
	}
	defer func() {
		if closeErr := application.Close(); closeErr != nil {
			log.Error().Err(closeErr).Msg("application shutdown cleanup failed")
		}
	}()

	listener, err := net.Listen("tcp", cfg.HTTP.Address())
	if err != nil {
		log.Error().Err(err).Str("address", cfg.HTTP.Address()).Msg("http listener failed")
		return 1
	}

	srv := server.New(cfg.HTTP, application.Handler())

	// Every configured listener runs concurrently; the first failure (or the
	// termination signal) cancels rootCtx so the remaining servers shut down.
	errCh := make(chan error, 3)
	servers := 0
	go func() {
		errCh <- server.Run(rootCtx, srv, listener, cfg.HTTP.ShutdownTimeout, log)
	}()
	servers++

	if cfg.Observability.GRPCEnabled {
		grpcListener, err := net.Listen("tcp", cfg.Observability.GRPCAddress())
		if err != nil {
			log.Error().Err(err).Str("address", cfg.Observability.GRPCAddress()).Msg("grpc listener failed")
			return 1
		}
		grpcServer := grpcsrv.New(cfg.Observability.OTLPServiceName, application.Metrics(), log)
		go func() {
			errCh <- grpcsrv.Run(rootCtx, grpcServer, grpcListener, cfg.HTTP.ShutdownTimeout, log)
		}()
		servers++
	}

	if cfg.Observability.PprofEnabled {
		pprofListener, err := net.Listen("tcp", cfg.Observability.PprofAddress())
		if err != nil {
			log.Error().Err(err).Str("address", cfg.Observability.PprofAddress()).Msg("pprof listener failed")
			return 1
		}
		pprofServer := server.NewPprofServer(cfg.Observability.PprofAddress())
		go func() {
			errCh <- server.Run(rootCtx, pprofServer, pprofListener, 5*time.Second, log)
		}()
		servers++
	}

	var firstErr error
	for i := 0; i < servers; i++ {
		if err := <-errCh; err != nil && firstErr == nil {
			firstErr = err
			stop() // cancel the remaining listeners
		}
	}
	if firstErr != nil {
		log.Error().Err(firstErr).Msg("server stopped with error")
		return 1
	}

	if err := application.Close(); err != nil {
		log.Error().Err(err).Msg("application cleanup failed")
		return 1
	}
	log.Info().Msg("nusantara finance api stopped")
	return 0
}
