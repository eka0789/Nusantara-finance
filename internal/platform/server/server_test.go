package server

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

type requestResult struct {
	status int
	err    error
}

func startTestServer(t *testing.T, handler http.Handler, shutdownTimeout time.Duration) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() {
		runErr <- Run(ctx, srv, listener, shutdownTimeout, zerolog.Nop())
	}()
	return "http://" + listener.Addr().String(), cancel, runErr
}

func TestRunGracefulShutdownFinishesInFlightRequest(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	address, cancel, runErr := startTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusNoContent)
	}), 2*time.Second)

	resultCh := make(chan requestResult, 1)
	go func() {
		resp, err := (&http.Client{Timeout: 3 * time.Second}).Get(address)
		if err != nil {
			resultCh <- requestResult{err: err}
			return
		}
		_ = resp.Body.Close()
		resultCh <- requestResult{status: resp.StatusCode}
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not reach handler")
	}

	cancel()
	time.Sleep(50 * time.Millisecond)
	close(release)

	select {
	case result := <-resultCh:
		if result.err != nil {
			t.Fatalf("in-flight request failed during graceful shutdown: %v", result.err)
		}
		if result.status != http.StatusNoContent {
			t.Fatalf("unexpected status: %d", result.status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight request did not finish")
	}

	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run returned error after graceful shutdown: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return")
	}
}

func TestRunShutdownTimeoutForceCloses(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)

	address, cancel, runErr := startTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusOK)
	}), 40*time.Millisecond)

	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		resp, err := (&http.Client{Timeout: 2 * time.Second}).Get(address)
		if err == nil {
			_ = resp.Body.Close()
		}
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not reach handler")
	}
	cancel()

	select {
	case err := <-runErr:
		if err == nil || !strings.Contains(err.Error(), "graceful shutdown") {
			t.Fatalf("expected graceful shutdown error, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after forced close")
	}

	select {
	case <-clientDone:
	case <-time.After(2 * time.Second):
		t.Fatal("client connection was not closed")
	}
}

func TestRunReturnsServeError(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	_ = listener.Close()

	err = Run(context.Background(), &http.Server{}, listener, time.Second, zerolog.Nop())
	if err == nil || !strings.Contains(err.Error(), "http server") {
		t.Fatalf("expected serve error, got %v", err)
	}
}

func TestRunValidatesArguments(t *testing.T) {
	if err := Run(context.Background(), nil, nil, time.Second, zerolog.Nop()); err == nil {
		t.Fatal("expected error for nil server and listener")
	}
}
