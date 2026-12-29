// Package migrations embeds versioned SQL migrations into the binary so the
// API and migration job never depend on a separate migration file bundle.
package migrations

import "embed"

// FS contains every .sql migration in this directory.
//
//go:embed *.sql
var FS embed.FS
