// Package buildinfo exposes immutable deployment metadata injected at build time.
package buildinfo

import "runtime"

var (
	// Version is the application version, injected with -ldflags.
	Version = "dev"
	// Commit is the source revision, injected with -ldflags.
	Commit = "unknown"
	// BuildTime is the RFC3339 build timestamp, injected with -ldflags.
	BuildTime = "unknown"
)

// Info describes the running build.
type Info struct {
	Service   string `json:"service"`
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildTime string `json:"buildTime"`
	GoVersion string `json:"goVersion"`
}

// Current returns metadata for this binary.
func Current(service string) Info {
	return Info{
		Service:   service,
		Version:   Version,
		Commit:    Commit,
		BuildTime: BuildTime,
		GoVersion: runtime.Version(),
	}
}
