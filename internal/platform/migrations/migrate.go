// Package migrations runs the embedded golang-migrate migrations.
package migrations

import (
	"errors"
	"fmt"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"

	migrationfiles "github.com/nusantara-finance/nusantara-finance/migrations"
)

// State describes the migration version recorded in the database.
type State struct {
	Version uint   `json:"version"`
	Dirty   bool   `json:"dirty"`
	Changed bool   `json:"changed"`
	Message string `json:"message,omitempty"`
}

// Up applies every pending migration.
func Up(databaseURL string) (State, error) {
	m, err := open(databaseURL)
	if err != nil {
		return State{}, err
	}
	defer closeMigrator(m)

	changed := true
	err = m.Up()
	if errors.Is(err, migrate.ErrNoChange) {
		changed = false
	} else if err != nil {
		return State{}, fmt.Errorf("apply migrations up: %w", err)
	}
	return current(m, changed, "migrations are up to date")
}

// Steps applies a positive number of up migrations or a negative number of
// down migrations. Zero is rejected.
func Steps(databaseURL string, steps int) (State, error) {
	if steps == 0 {
		return State{}, fmt.Errorf("steps must not be zero")
	}
	m, err := open(databaseURL)
	if err != nil {
		return State{}, err
	}
	defer closeMigrator(m)

	changed := true
	err = m.Steps(steps)
	if errors.Is(err, migrate.ErrNoChange) {
		changed = false
	} else if err != nil {
		return State{}, fmt.Errorf("apply %d migration steps: %w", steps, err)
	}

	version, dirty, versionErr := m.Version()
	if errors.Is(versionErr, migrate.ErrNilVersion) {
		return State{Changed: changed, Message: "no migrations applied"}, nil
	}
	if versionErr != nil {
		return State{}, fmt.Errorf("read migration version: %w", versionErr)
	}
	return State{Version: version, Dirty: dirty, Changed: changed}, nil
}

// Version returns the current migration version.
func Version(databaseURL string) (State, error) {
	m, err := open(databaseURL)
	if err != nil {
		return State{}, err
	}
	defer closeMigrator(m)
	return current(m, false, "current migration version")
}

func open(databaseURL string) (*migrate.Migrate, error) {
	if databaseURL == "" {
		return nil, fmt.Errorf("database URL is empty")
	}
	source, err := iofs.New(migrationfiles.FS, ".")
	if err != nil {
		return nil, fmt.Errorf("open embedded migrations: %w", err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", source, databaseURL)
	if err != nil {
		_ = source.Close()
		return nil, fmt.Errorf("create migrator: %w", err)
	}
	return m, nil
}

func current(m *migrate.Migrate, changed bool, message string) (State, error) {
	version, dirty, err := m.Version()
	if errors.Is(err, migrate.ErrNilVersion) {
		return State{Changed: changed, Message: "no migrations applied"}, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("read migration version: %w", err)
	}
	return State{Version: version, Dirty: dirty, Changed: changed, Message: message}, nil
}

func closeMigrator(m *migrate.Migrate) {
	_, _ = m.Close()
}
