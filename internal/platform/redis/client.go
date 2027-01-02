// Package redis owns the Redis client used for caching and rate limiting.
package redis

import (
	"context"
	"crypto/tls"
	"fmt"

	goredis "github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/telemetry"
)

// Client wraps go-redis. It is safe for concurrent use.
type Client struct {
	client *goredis.Client
}

// Open creates the client and verifies connectivity with PING.
func Open(ctx context.Context, cfg config.RedisConfig, log zerolog.Logger) (*Client, error) {
	var opts *goredis.Options
	var err error
	if cfg.URL != "" {
		opts, err = goredis.ParseURL(cfg.URL)
		if err != nil {
			return nil, fmt.Errorf("parse redis URL: %w", err)
		}
	} else {
		opts = &goredis.Options{
			Addr:     cfg.Addr,
			Username: cfg.Username,
			Password: cfg.Password,
			DB:       cfg.DB,
		}
		if cfg.TLS {
			opts.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		}
	}
	opts.DialTimeout = cfg.ConnectTimeout
	opts.ReadTimeout = cfg.ReadTimeout
	opts.WriteTimeout = cfg.WriteTimeout

	client := goredis.NewClient(opts)
	client.AddHook(telemetry.NewRedisHook("nusantara-finance", opts.Addr))
	pingCtx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("connect to redis: %w", err)
	}

	log.Info().Msg("redis client ready")
	return &Client{client: client}, nil
}

// Client exposes the underlying go-redis client for later phases.
func (c *Client) Client() *goredis.Client {
	if c == nil {
		return nil
	}
	return c.client
}

// Ping checks Redis connectivity.
func (c *Client) Ping(ctx context.Context) error {
	if c == nil || c.client == nil {
		return fmt.Errorf("redis is not initialized")
	}
	return c.client.Ping(ctx).Err()
}

// Close releases Redis connections.
func (c *Client) Close() error {
	if c == nil || c.client == nil {
		return nil
	}
	return c.client.Close()
}
