// Command migrate applies, rolls back, and inspects database migrations.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/nusantara-finance/nusantara-finance/internal/platform/config"
	"github.com/nusantara-finance/nusantara-finance/internal/platform/logger"
	platformmigrations "github.com/nusantara-finance/nusantara-finance/internal/platform/migrations"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		usage()
		return 2
	}

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration error:", err)
		return 1
	}
	log, err := logger.New(cfg.App.LogLevel, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "logger error:", err)
		return 1
	}

	dbURL := cfg.Database.ConnectionString()
	var state platformmigrations.State
	switch args[0] {
	case "up":
		state, err = platformmigrations.Up(dbURL)
	case "down":
		fs := flag.NewFlagSet("down", flag.ContinueOnError)
		steps := fs.Int("steps", 1, "number of migrations to roll back")
		allowProduction := fs.Bool("allow-production", false, "allow rollback while APP_ENV=production")
		if parseErr := fs.Parse(args[1:]); parseErr != nil {
			return 2
		}
		if cfg.App.IsProduction() && !*allowProduction {
			fmt.Fprintln(os.Stderr, "refusing rollback in production without -allow-production")
			return 2
		}
		state, err = platformmigrations.Steps(dbURL, -*steps)
	case "version":
		state, err = platformmigrations.Version(dbURL)
	default:
		usage()
		return 2
	}

	if err != nil {
		log.Error().Err(err).Str("command", args[0]).Msg("migration failed")
		return 1
	}
	out, _ := json.Marshal(state)
	fmt.Println(string(out))
	return 0
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: migrate <up|down [-steps N] [-allow-production]|version>")
}
