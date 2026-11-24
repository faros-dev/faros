package tunnel_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/grpc"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
	"github.com/railgrid/reagent/pkg/tunnel"
)

type fakeRunner struct {
	reagentv1.UnimplementedRunnerServiceServer
}

func (fakeRunner) Info(context.Context, *reagentv1.InfoRequest) (*reagentv1.RunnerInfo, error) {
	return &reagentv1.RunnerInfo{Hostname: "test-host"}, nil
}

// controlPlane accepts tunnels from callers presenting the right credential
// and hands each resulting client connection to the test.
func controlPlane(t *testing.T, credential string) (*httptest.Server, <-chan *grpc.ClientConn, <-chan struct{}) {
	t.Helper()
	conns := make(chan *grpc.ClientConn, 1)
	closed := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc(tunnel.Path, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+credential {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		cc, done, err := tunnel.Accept(w, r)
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		conns <- cc
		<-done
		close(closed)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, conns, closed
}

func newRunnerServer() *grpc.Server {
	s := grpc.NewServer()
	reagentv1.RegisterRunnerServiceServer(s, fakeRunner{})
	return s
}

// The runner dials out, and the control plane then calls the runner.
func TestControlPlaneCallsRunnerOverTunnel(t *testing.T) {
	srv, conns, closed := controlPlane(t, "secret")

	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- tunnel.Serve(ctx, srv.URL, "secret", newRunnerServer(), nil) }()

	var cc *grpc.ClientConn
	select {
	case cc = <-conns:
	case <-time.After(5 * time.Second):
		t.Fatal("runner never connected")
	}
	defer cc.Close()

	callCtx, callCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer callCancel()
	client := reagentv1.NewRunnerServiceClient(cc)
	for i := 0; i < 3; i++ {
		info, err := client.Info(callCtx, &reagentv1.InfoRequest{})
		if err != nil {
			t.Fatalf("call %d over tunnel: %v", i, err)
		}
		if info.GetHostname() != "test-host" {
			t.Fatalf("hostname = %q", info.GetHostname())
		}
	}

	// Stopping the runner must be visible to the control plane.
	cancel()
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("Serve after cancel: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return after cancel")
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("control plane did not notice the tunnel closing")
	}
}

// The control plane dropping the tunnel must make Serve return an error, so
// the runner reconnects.
func TestServeReturnsWhenControlPlaneDrops(t *testing.T) {
	srv, conns, _ := controlPlane(t, "secret")

	served := make(chan error, 1)
	go func() { served <- tunnel.Serve(context.Background(), srv.URL, "secret", newRunnerServer(), nil) }()

	var cc *grpc.ClientConn
	select {
	case cc = <-conns:
	case <-time.After(5 * time.Second):
		t.Fatal("runner never connected")
	}
	callCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := reagentv1.NewRunnerServiceClient(cc).Info(callCtx, &reagentv1.InfoRequest{}); err != nil {
		t.Fatalf("call over tunnel: %v", err)
	}
	cc.Close()

	select {
	case err := <-served:
		if err == nil {
			t.Fatal("Serve returned nil after the control plane dropped the tunnel")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return after the control plane dropped the tunnel")
	}
}

func TestServeRejectsBadCredential(t *testing.T) {
	srv, _, _ := controlPlane(t, "secret")
	err := tunnel.Serve(context.Background(), srv.URL, "wrong", newRunnerServer(), nil)
	if !errors.Is(err, tunnel.ErrUnauthorized) {
		t.Fatalf("err = %v, want ErrUnauthorized", err)
	}
}
