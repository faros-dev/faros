// Package client dials the control plane's gRPC API.
package client

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/url"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

type bearer struct {
	token  string
	secure bool
}

func (b bearer) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + b.token}, nil
}

func (b bearer) RequireTransportSecurity() bool { return b.secure }

// Dial connects to a server given its http(s) URL. A non-empty token is sent
// as a bearer credential on every call.
func Dial(serverURL, token string) (*grpc.ClientConn, error) {
	u, err := url.Parse(serverURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid server URL %q", serverURL)
	}
	var opts []grpc.DialOption
	port := u.Port()
	secure := false
	switch u.Scheme {
	case "https":
		secure = true
		if port == "" {
			port = "443"
		}
		opts = append(opts, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})))
	case "http":
		if port == "" {
			port = "80"
		}
		opts = append(opts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	default:
		return nil, fmt.Errorf("server URL %q must start with http:// or https://", serverURL)
	}
	if token != "" {
		opts = append(opts, grpc.WithPerRPCCredentials(bearer{token: token, secure: secure}))
	}
	return grpc.NewClient(net.JoinHostPort(u.Hostname(), port), opts...)
}
