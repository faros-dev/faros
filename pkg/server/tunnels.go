package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
	"github.com/railgrid/reagent/pkg/store"
	"github.com/railgrid/reagent/pkg/tunnel"
)

const runnerHeartbeat = 15 * time.Second

// tunnelRegistry maps runner IDs to the reverse-dialed connections held by
// this replica. Routing between replicas is not implemented yet: with more
// than one replica, a run can only be dispatched by the replica that holds the
// runner's tunnel.
type tunnelRegistry struct {
	mu    sync.Mutex
	conns map[string]*grpc.ClientConn
}

func newTunnelRegistry() *tunnelRegistry {
	return &tunnelRegistry{conns: map[string]*grpc.ClientConn{}}
}

// put registers a tunnel, closing any earlier one for the same runner.
func (t *tunnelRegistry) put(runnerID string, cc *grpc.ClientConn) {
	t.mu.Lock()
	old := t.conns[runnerID]
	t.conns[runnerID] = cc
	t.mu.Unlock()
	if old != nil {
		old.Close()
	}
}

// remove forgets a tunnel if it is still the current one for the runner, and
// reports whether it was.
func (t *tunnelRegistry) remove(runnerID string, cc *grpc.ClientConn) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conns[runnerID] != cc {
		return false
	}
	delete(t.conns, runnerID)
	return true
}

// get returns the connection to a runner, or nil if this replica holds none.
func (t *tunnelRegistry) get(runnerID string) *grpc.ClientConn {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.conns[runnerID]
}

// ids lists the runners this replica can reach.
func (t *tunnelRegistry) ids() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	ids := make([]string, 0, len(t.conns))
	for id := range t.conns {
		ids = append(ids, id)
	}
	return ids
}

// drop closes a runner's tunnel, if this replica holds one.
func (t *tunnelRegistry) drop(runnerID string) {
	t.mu.Lock()
	cc := t.conns[runnerID]
	t.mu.Unlock()
	if cc != nil {
		cc.Close()
	}
}

func (t *tunnelRegistry) closeAll() {
	t.mu.Lock()
	conns := make([]*grpc.ClientConn, 0, len(t.conns))
	for _, cc := range t.conns {
		conns = append(conns, cc)
	}
	t.mu.Unlock()
	for _, cc := range conns {
		cc.Close()
	}
}

// handleTunnel authenticates a runner and holds its reverse-dialed connection
// for as long as it stays up.
func (s *Server) handleTunnel(w http.ResponseWriter, r *http.Request) {
	credential, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		http.Error(w, "missing runner credential", http.StatusUnauthorized)
		return
	}
	runner, err := s.store.RunnerByCredential(r.Context(), credential)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "unknown runner credential", http.StatusUnauthorized)
		return
	}
	if err != nil {
		s.log.Error("runner lookup failed", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	cc, done, err := tunnel.Accept(w, r)
	if err != nil {
		s.log.Warn("tunnel upgrade failed", "runner", runner.Name, "error", err)
		return
	}
	defer cc.Close()
	s.tunnels.put(runner.ID, cc)

	log := s.log.With("runner", runner.Name, "runner_id", runner.ID)
	// The request context ends when the handler returns, which is when the
	// tunnel ends; background work below must not be tied to anything shorter.
	ctx := context.WithoutCancel(r.Context())
	client := reagentv1.NewRunnerServiceClient(cc)

	// report asks the runner about itself and records that it is alive.
	report := func() error {
		callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		info, err := client.Info(callCtx, &reagentv1.InfoRequest{})
		if err != nil {
			return err
		}
		return s.store.RunnerSeen(callCtx, runner.ID, info.GetHostname(), info.GetVersion(), info.GetHarnesses())
	}

	if err := report(); err != nil {
		log.Warn("runner did not answer over its tunnel", "error", err)
	} else {
		log.Info("runner connected")
		// Runs may have been waiting for exactly this runner.
		s.wakeDispatcher()
		ticker := time.NewTicker(runnerHeartbeat)
		defer ticker.Stop()
	loop:
		for {
			select {
			case <-done:
				break loop
			case <-ticker.C:
				if err := report(); err != nil {
					// Covers a dead tunnel and a runner deleted meanwhile.
					log.Info("dropping runner tunnel", "reason", err)
					break loop
				}
			}
		}
	}

	if s.tunnels.remove(runner.ID, cc) {
		if err := s.store.RunnerDisconnected(ctx, runner.ID); err != nil {
			log.Error("could not mark runner disconnected", "error", err)
		}
	}
	log.Info("runner disconnected")
}
