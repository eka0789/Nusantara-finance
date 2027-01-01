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
	"github.com/nusantara-finance/nusantara-finance/internal/platform/logger"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/server"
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
	if err := server.Run(rootCtx, srv, listener, cfg.HTTP.ShutdownTimeout, log); err != nil {
		log.Error().Err(err).Msg("http server stopped with error")
		return 1
	}

	if err := application.Close(); err != nil {
		log.Error().Err(err).Msg("application cleanup failed")
		return 1
	}
	log.Info().Msg("nusantara finance api stopped")
	return 0
}
