// Package tunnel implements the reverse dialer between runners and the control
// plane.
//
// The runner dials the control plane over a WebSocket. Once connected, the
// roles flip: the runner serves gRPC on its end of the connection and the
// control plane is the client. Runners therefore need no inbound connectivity.
package tunnel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// Path is where the control plane accepts tunnels.
const Path = "/tunnel"

// ErrUnauthorized means the control plane rejected the runner's credential.
var ErrUnauthorized = errors.New("credential rejected by the server")

// conn is a net.Conn that reports when it stops being usable.
type conn struct {
	net.Conn
	once sync.Once
	done chan struct{}
}

func newConn(c net.Conn) *conn { return &conn{Conn: c, done: make(chan struct{})} }

func (c *conn) markDone() { c.once.Do(func() { close(c.done) }) }

func (c *conn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err != nil {
		c.markDone()
	}
	return n, err
}

func (c *conn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if err != nil {
		c.markDone()
	}
	return n, err
}

func (c *conn) Close() error {
	c.markDone()
	return c.Conn.Close()
}

// Accept upgrades an authenticated HTTP request to a tunnel and returns a gRPC
// client connection to the runner at the other end, plus a channel that closes
// when the tunnel dies. The caller must Close the returned connection.
//
// Authentication is the caller's job and must happen before Accept.
func Accept(w http.ResponseWriter, r *http.Request) (*grpc.ClientConn, <-chan struct{}, error) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return nil, nil, err
	}
	ws.SetReadLimit(-1)
	// The tunnel outlives the HTTP request context on purpose; it is closed
	// through the returned connection.
	c := newConn(websocket.NetConn(context.Background(), ws, websocket.MessageBinary))

	// gRPC dials lazily and redials on failure. The tunnel can be handed out
	// exactly once; a redial means it is dead.
	var used sync.Once
	dial := func(context.Context, string) (net.Conn, error) {
		var out net.Conn
		used.Do(func() { out = c })
		if out == nil {
			c.markDone()
			return nil, errors.New("tunnel closed")
		}
		return out, nil
	}
	cc, err := grpc.NewClient("passthrough:///runner",
		grpc.WithContextDialer(dial),
		grpc.WithTransportCredentials(insecure.NewCredentials()), // the WebSocket carries TLS
	)
	if err != nil {
		c.Close()
		return nil, nil, err
	}
	go func() {
		<-c.done
		c.Conn.Close()
	}()
	return cc, c.done, nil
}

// singleListener hands one connection to a gRPC server.
type singleListener struct {
	c      *conn
	ch     chan net.Conn
	once   sync.Once
	closed chan struct{}
}

func newSingleListener(c *conn) *singleListener {
	l := &singleListener{c: c, ch: make(chan net.Conn, 1), closed: make(chan struct{})}
	l.ch <- c
	return l
}

func (l *singleListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.closed:
	case <-l.c.done:
	}
	return nil, net.ErrClosed
}

func (l *singleListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *singleListener) Addr() net.Addr { return l.c.LocalAddr() }

// Serve dials the control plane, then serves srv over the tunnel until the
// tunnel drops or ctx is cancelled. It returns nil on a clean shutdown,
// ErrUnauthorized if the credential was rejected, and the transport error
// otherwise. onConnected, if set, is called once the tunnel is up.
func Serve(ctx context.Context, serverURL, credential string, srv *grpc.Server, onConnected func()) error {
	wsURL, err := websocketURL(serverURL, Path)
	if err != nil {
		return err
	}
	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + credential}},
	})
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return ErrUnauthorized
		}
		return fmt.Errorf("dial %s: %w", wsURL, err)
	}
	ws.SetReadLimit(-1)
	c := newConn(websocket.NetConn(context.WithoutCancel(ctx), ws, websocket.MessageBinary))
	defer c.Close()

	if onConnected != nil {
		onConnected()
	}

	served := make(chan error, 1)
	go func() { served <- srv.Serve(newSingleListener(c)) }()

	select {
	case <-ctx.Done():
		stopped := make(chan struct{})
		go func() { srv.GracefulStop(); close(stopped) }()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			srv.Stop()
		}
		return nil
	case <-c.done:
		srv.Stop()
		<-served
		return errors.New("tunnel closed")
	}
}

func websocketURL(serverURL, path string) (string, error) {
	u, err := url.Parse(serverURL)
	if err != nil {
		return "", fmt.Errorf("invalid server URL %q: %w", serverURL, err)
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("server URL %q must start with http:// or https://", serverURL)
	}
	u.Path = strings.TrimRight(u.Path, "/") + path
	return u.String(), nil
}
