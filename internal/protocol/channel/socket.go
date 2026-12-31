package channel

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptrace"
	"syscall"

	"github.com/coder/websocket"
)

// Subprotocol is agreed on by two ends whose windows can grow. An end that does not know it keeps every window at its
// first size, so the other must do the same.
const Subprotocol = "vontask.sessions.v2"

// Accept answers a request for a link. It has written the response when it fails.
func Accept(w http.ResponseWriter, r *http.Request) (*websocket.Conn, error) {
	return websocket.Accept(&interceptor{ResponseWriter: w}, r, &websocket.AcceptOptions{
		Subprotocols: []string{Subprotocol},
	})
}

// Dial connects to an end that calls Accept.
func Dial(ctx context.Context, address string, client *http.Client, header http.Header) (*websocket.Conn, error) {
	traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { restrain(info.Conn) },
	})

	socket, response, err := websocket.Dial(traced, address, &websocket.DialOptions{
		HTTPClient: client, HTTPHeader: header, Subprotocols: []string{Subprotocol},
	})

	if response != nil && response.Body != nil {
		_ = response.Body.Close()
	}

	return socket, err
}

// interceptor reaches the connection below a WebSocket, which the library does not reveal.
type interceptor struct {
	http.ResponseWriter
}

func (interceptor *interceptor) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	connection, buffer, err := http.NewResponseController(interceptor.ResponseWriter).Hijack()

	if err == nil {
		restrain(connection)
	}

	return connection, buffer, err
}

// restrain keeps the kernel from queueing far more than it can send. Links work without it, only less responsively.
func restrain(connection net.Conn) {
	if secured, ok := connection.(interface{ NetConn() net.Conn }); ok {
		connection = secured.NetConn()
	}

	source, ok := connection.(syscall.Conn)

	if !ok {
		return
	}

	if raw, err := source.SyscallConn(); err == nil {
		_ = raw.Control(limitUnsent)
	}
}
