// Package health implements liveness and dependency readiness probes.
package health

import (
	"context"
	"sync"
	"time"
)

// Probe checks one dependency. Check must respect context cancellation.
type Probe struct {
	Name  string
	Check func(context.Context) error
}

// Checker runs probes concurrently, each bounded by Timeout.
type Checker struct {
	timeout time.Duration
	probes  []Probe
}

// NewChecker creates a readiness checker. Probing panics are treated as down.
func NewChecker(timeout time.Duration, probes ...Probe) *Checker {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &Checker{timeout: timeout, probes: append([]Probe(nil), probes...)}
}

// Check runs every probe and returns per-dependency status ("up" or "down")
// plus whether all dependencies are up. Internal error text is never returned.
func (c *Checker) Check(ctx context.Context) (map[string]string, bool) {
	if c == nil {
		return map[string]string{}, false
	}
	statuses := make(map[string]string, len(c.probes))
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, probe := range c.probes {
		probe := probe
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok := false
			defer func() {
				if recover() != nil {
					ok = false
				}
				status := "down"
				if ok {
					status = "up"
				}
				mu.Lock()
				statuses[probe.Name] = status
				mu.Unlock()
			}()

			probeCtx, cancel := context.WithTimeout(ctx, c.timeout)
			defer cancel()
			ok = probe.Check != nil && probe.Check(probeCtx) == nil
		}()
	}
	wg.Wait()

	for _, status := range statuses {
		if status != "up" {
			return statuses, false
		}
	}
	return statuses, true
}
