// Package client dials the control plane's gRPC API.
package client

import (
	"context"
	"fmt"
	"net"
	"net/url"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/railgrid/reagent/pkg/tunnel"
)

type bearer struct{ token string }

func (b bearer) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + b.token}, nil
}

// RequireTransportSecurity is false because gRPC does no TLS of its own here:
// the WebSocket underneath does, whenever the server URL is https.
func (b bearer) RequireTransportSecurity() bool { return false }

// Dial connects to a server given its http(s) URL. A non-empty token is sent
// as a bearer credential on every call.
//
// The gRPC connection runs inside a WebSocket to the server (tunnel.APIPath)
// rather than as plain gRPC, so it works through proxies that only pass
// ordinary HTTP and WebSockets.
func Dial(serverURL, token string) (*grpc.ClientConn, error) {
	u, err := url.Parse(serverURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid server URL %q", serverURL)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("server URL %q must start with http:// or https://", serverURL)
	}
	opts := []grpc.DialOption{
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return tunnel.DialAPI(ctx, serverURL)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()), // the WebSocket carries TLS
	}
	if token != "" {
		opts = append(opts, grpc.WithPerRPCCredentials(bearer{token: token}))
	}
	return grpc.NewClient("passthrough:///"+u.Host, opts...)
}
