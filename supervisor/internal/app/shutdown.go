package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"google.golang.org/grpc"
)

// Allow final lease releases and client closes after the request deadline.
const cleanupTimeout = 5 * time.Second

// The serving goroutine owns the clients, including their deferred Close
// calls. If even cancellation stalls, Main exits with an error without
// closing clients underneath live work.
func runServer(ctx context.Context, handover time.Duration, serve func(context.Context, context.CancelCauseFunc) error) error {
	running, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	done := make(chan error, 1)
	go func() { done <- serve(running, stop) }()
	select {
	case err := <-done:
		return err
	case <-running.Done():
	}
	limit := shutdownTimeout + cleanupTimeout
	if ctx.Err() != nil {
		limit += handover
	}
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		return errors.Join(context.Cause(running), fmt.Errorf("shutdown exceeded %s: %w", limit, context.DeadlineExceeded))
	}
}

// http.Server.Shutdown does not wait for hijacked WebSockets. On timeout
// even ordinary requests may still be releasing workspace leases.
type httpServer struct {
	http.Server
	active sync.RWMutex
	cancel context.CancelFunc
}

func newHTTPServer(handler http.Handler) *httpServer {
	ctx, cancel := context.WithCancel(context.Background())
	s := &httpServer{cancel: cancel}
	s.ReadHeaderTimeout = 10 * time.Second
	s.BaseContext = func(net.Listener) context.Context { return ctx }
	s.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.active.RLock()
		defer s.active.RUnlock()
		if ctx.Err() == nil {
			handler.ServeHTTP(w, r)
		}
	})
	return s
}

func (s *httpServer) shutdown(ctx context.Context) error {
	err := s.Shutdown(ctx)
	s.cancel()
	if err != nil {
		s.Close()
	}
	// After cancellation a late handler cannot enter the API.
	s.active.Lock()
	s.active.Unlock()
	return err
}

func stopGateway(ctx context.Context, server *grpc.Server) error {
	done := make(chan struct{})
	go func() {
		server.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		// A gateway stream can be waiting for its next request indefinitely.
		server.Stop()
		<-done
		return ctx.Err()
	}
}
