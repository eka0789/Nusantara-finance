package health

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestCheckerRunsProbesConcurrently(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	probe := func(context.Context) error {
		started <- struct{}{}
		<-release
		return nil
	}
	checker := NewChecker(time.Second,
		Probe{Name: "first", Check: probe},
		Probe{Name: "second", Check: probe},
	)

	result := make(chan map[string]string, 1)
	go func() {
		statuses, ok := checker.Check(context.Background())
		if !ok {
			t.Errorf("expected ready, got %v", statuses)
		}
		result <- statuses
	}()

	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			close(release)
			t.Fatal("probes did not run concurrently")
		}
	}
	close(release)

	select {
	case statuses := <-result:
		if statuses["first"] != "up" || statuses["second"] != "up" {
			t.Fatalf("unexpected statuses: %v", statuses)
		}
	case <-time.After(time.Second):
		t.Fatal("checker did not finish")
	}
}

func TestCheckerMarksFailuresTimeoutsAndPanicsDown(t *testing.T) {
	checker := NewChecker(30*time.Millisecond,
		Probe{Name: "ok", Check: func(context.Context) error { return nil }},
		Probe{Name: "error", Check: func(context.Context) error { return errors.New("secret error") }},
		Probe{Name: "timeout", Check: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}},
		Probe{Name: "panic", Check: func(context.Context) error { panic("secret panic") }},
		Probe{Name: "nil", Check: nil},
	)

	statuses, ok := checker.Check(context.Background())
	if ok {
		t.Fatal("checker should not be ready")
	}
	if statuses["ok"] != "up" {
		t.Fatalf("ok probe status=%q", statuses["ok"])
	}
	for _, name := range []string{"error", "timeout", "panic", "nil"} {
		if statuses[name] != "down" {
			t.Fatalf("%s probe status=%q, want down", name, statuses[name])
		}
	}
	for name, status := range statuses {
		if status != "up" && status != "down" {
			t.Fatalf("probe %s leaked non-status value %q", name, status)
		}
	}
}

func TestNilCheckerIsNotReady(t *testing.T) {
	var checker *Checker
	if _, ok := checker.Check(context.Background()); ok {
		t.Fatal("nil checker must not be ready")
	}
}

func TestCheckerWithNoProbesIsReady(t *testing.T) {
	statuses, ok := NewChecker(time.Second).Check(context.Background())
	if !ok || len(statuses) != 0 {
		t.Fatalf("empty checker should be ready with no statuses: %v %v", statuses, ok)
	}
}
