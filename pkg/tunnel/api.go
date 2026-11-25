package tunnel

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"sync"

	"github.com/coder/websocket"
)

// APIPath is where the control plane accepts gRPC API connections carried
// over a WebSocket.
//
// The CLI and runners call the API this way instead of as plain gRPC because
// plain gRPC needs HTTP/2 with trailers end to end, and proxies in front of
// the server often refuse it (Cloudflare answers 403 unless gRPC is switched
// on for the zone). A WebSocket passes wherever the runner tunnel passes.
const APIPath = "/grpc"

// APIListener is a net.Listener whose connections are WebSockets accepted by
// its HTTP handler. Give it to grpc.Server.Serve and mount it at APIPath.
type APIListener struct {
	conns  chan net.Conn
	once   sync.Once
	closed chan struct{}
}

func NewAPIListener() *APIListener {
	return &APIListener{conns: make(chan net.Conn), closed: make(chan struct{})}
}

// ServeHTTP upgrades the request and hands the connection to the gRPC server.
// It authenticates nobody: every call on the connection carries its own
// credential and passes the server's interceptors, as over plain gRPC.
func (l *APIListener) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Accept refuses a browser request from another origin.
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	// The connection is read as a stream, so no message is buffered whole;
	// gRPC enforces its own message size limit.
	ws.SetReadLimit(-1)
	// The connection outlives the HTTP request; the gRPC server closes it.
	c := websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
	select {
	case l.conns <- c:
	case <-l.closed:
		c.Close()
	}
}

func (l *APIListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *APIListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *APIListener) Addr() net.Addr { return apiAddr{} }

type apiAddr struct{}

func (apiAddr) Network() string { return "websocket" }
func (apiAddr) String() string  { return APIPath }

// DialAPI opens one connection to the control plane's gRPC API. Use it as the
// context dialer of a gRPC client; TLS, if any, is the WebSocket's.
func DialAPI(ctx context.Context, serverURL string) (net.Conn, error) {
	wsURL, err := websocketURL(serverURL, APIPath)
	if err != nil {
		return nil, err
	}
	ws, resp, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			return nil, fmt.Errorf("%s answered %s instead of opening a connection; the server may be older than this client, or a proxy in between does not pass WebSockets", wsURL, resp.Status)
		}
		return nil, fmt.Errorf("dial %s: %w", wsURL, err)
	}
	ws.SetReadLimit(-1)
	return websocket.NetConn(context.Background(), ws, websocket.MessageBinary), nil
}
