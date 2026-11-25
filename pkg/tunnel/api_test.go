package tunnel

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// A gRPC call made through DialAPI reaches a gRPC server fed by APIListener,
// over nothing but an HTTP/1.1 WebSocket.
func TestAPIOverWebSocket(t *testing.T) {
	srv := grpc.NewServer()
	healthpb.RegisterHealthServer(srv, health.NewServer())
	l := NewAPIListener()
	go srv.Serve(l) //nolint:errcheck
	defer srv.Stop()

	mux := http.NewServeMux()
	mux.Handle("GET "+APIPath, l)
	hs := httptest.NewServer(mux)
	defer hs.Close()

	cc, err := grpc.NewClient("passthrough:///api",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return DialAPI(ctx, hs.URL) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := healthpb.NewHealthClient(cc)
	resp, err := client.Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("unary call: %v", err)
	}
	if resp.Status != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("status = %v", resp.Status)
	}
	stream, err := client.Watch(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatalf("stream: %v", err)
	}
}

// A server without the endpoint (an older one, or a proxy answering in its
// place) gives an error that says so.
func TestDialAPINotAWebSocket(t *testing.T) {
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("<html>")) })) //nolint:errcheck
	defer hs.Close()
	if _, err := DialAPI(context.Background(), hs.URL); err == nil {
		t.Fatal("expected an error")
	} else {
		t.Log(err)
	}
}
