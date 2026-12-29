// Package logger creates the application's structured Zerolog logger.
package logger

import (
	"fmt"
	"io"
	"time"

	"github.com/rs/zerolog"
)

func init() {
	zerolog.TimeFieldFormat = time.RFC3339Nano
	zerolog.TimestampFunc = func() time.Time { return time.Now().UTC() }
}

// New returns a JSON logger at the requested level. Valid levels are debug,
// info, warn, and error. It never logs request bodies, headers, or secrets.
func New(level string, out io.Writer) (zerolog.Logger, error) {
	var parsed zerolog.Level
	switch level {
	case "debug":
		parsed = zerolog.DebugLevel
	case "info":
		parsed = zerolog.InfoLevel
	case "warn":
		parsed = zerolog.WarnLevel
	case "error":
		parsed = zerolog.ErrorLevel
	default:
		return zerolog.Nop(), fmt.Errorf("log level must be debug, info, warn, or error")
	}
	return zerolog.New(out).With().Timestamp().Logger().Level(parsed), nil
}
