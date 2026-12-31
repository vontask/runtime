package sessions

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/protocol/channel"
)

const (
	// replicaHeader carries the time, a nonce, the agent, its connection, and one signature for each master key.
	replicaHeader = "Runtime-Replica"

	replicaPurpose = "vontask runtime replica sessions v1"

	// replicaValidity allows for clocks that differ.
	replicaValidity = 30 * time.Second
)

// forward opens the session through the server that holds the agent's channel. Each session has a connection of its
// own, so a stalled one cannot hold up another.
func (exchange *Exchange) forward(
	ctx context.Context,
	address string,
	agent uuid.UUID,
	connection uuid.UUID,
	session protocol.Session,
) (*channel.Stream, error) {
	proof, err := exchange.sign(agent, connection)

	if err != nil {
		return nil, err
	}

	limited, cancel := context.WithTimeout(ctx, dialTimeout)

	defer cancel()

	socket, response, err := websocket.Dial(limited, address+PathReplica, &websocket.DialOptions{
		HTTPClient: exchange.client, HTTPHeader: http.Header{replicaHeader: {proof}},
	})

	if response != nil && response.Body != nil {
		_ = response.Body.Close()
	}

	if err != nil {
		return nil, unreachable(fmt.Errorf("reach the server that holds the agent's channel: %w", err))
	}

	if !exchange.begin() {
		_ = socket.CloseNow()

		return nil, stopping()
	}

	link := channel.New(socket, 1, nil)

	go func() {
		defer exchange.working.Done()

		_ = link.Run(ctx)
	}()

	stream, err := link.Open(ctx, session)

	if err != nil {
		link.Close()

		return nil, err
	}

	context.AfterFunc(stream.Context(), link.Close)

	return stream, nil
}

// ServeReplica passes sessions from another server on to an agent. The other server has authorised and audited them.
func (exchange *Exchange) ServeReplica(w http.ResponseWriter, r *http.Request) {
	agent, connection, err := exchange.authenticate(r.Header.Get(replicaHeader))

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	line := exchange.lookup(agent, connection)

	if line == nil {
		httpapi.Fail(w, r, unreachable(nil))

		return
	}

	if !exchange.begin() {
		httpapi.Fail(w, r, stopping())

		return
	}

	defer exchange.working.Done()

	socket, err := websocket.Accept(w, r, nil)

	if err != nil {
		return
	}

	link := channel.New(socket, 1, func(near *channel.Stream) {
		var session protocol.Session

		if near.Opening(&session) != nil || session.AgentID != agent.String() {
			near.End("session_failed", "The session is not valid.")

			return
		}

		far, err := line.link.Open(near.Context(), session)

		if err != nil {
			endBoth(err, near)

			return
		}

		defer far.Close()

		connect(near, far)
	})

	// The agent's channel closes when this server stops, which must end this connection too.
	go func() {
		select {
		case <-line.link.Done():
			link.Close()
		case <-link.Done():
		}
	}()

	_ = link.Run(r.Context())
}

// connect copies in both directions until each side has finished or one of them fails.
func connect(near *channel.Stream, far *channel.Stream) {
	var copying sync.WaitGroup

	copying.Go(func() { relay(far, near) })

	relay(near, far)

	copying.Wait()
}

func relay(target *channel.Stream, source *channel.Stream) {
	_, err := io.Copy(target, source)

	switch {
	case err == nil:
		_ = target.Finish()
	case errors.Is(err, io.ErrClosedPipe):
		// The target has answered without reading everything. Its answer may still be on its way.
	default:
		endBoth(err, target, source)
	}
}

// endBoth passes the reason for a failure on in every direction.
func endBoth(err error, streams ...*channel.Stream) {
	reason := &channel.Fault{Code: codeLost, Message: "The connection to the agent was lost."}

	errors.As(err, &reason)

	for _, stream := range streams {
		stream.End(reason.Code, reason.Message)
	}
}

func (exchange *Exchange) sign(agent uuid.UUID, connection uuid.UUID) (string, error) {
	keys, err := exchange.derive()

	if err != nil {
		return "", err
	}

	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	content := strings.Join([]string{stamp, rand.Text(), agent.String(), connection.String()}, " ")
	proof := content

	// While a key is being replaced, the servers may not hold the same ones yet.
	for _, key := range keys {
		proof += " " + hex.EncodeToString(seal(key, content))
	}

	return proof, nil
}

func (exchange *Exchange) authenticate(proof string) (uuid.UUID, uuid.UUID, error) {
	const signed = 4

	refused := fault.New(http.StatusUnauthorized, "unauthenticated", "The server's signature is not valid.")
	parts := strings.Split(proof, " ")

	if len(parts) <= signed || len(parts) > signed+16 {
		return uuid.Nil, uuid.Nil, refused
	}

	seconds, err := strconv.ParseInt(parts[0], 10, 64)

	if err != nil || time.Since(time.Unix(seconds, 0)).Abs() > replicaValidity {
		return uuid.Nil, uuid.Nil, refused
	}

	keys, err := exchange.derive()

	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	content := strings.Join(parts[:signed], " ")
	valid := false

	for _, key := range keys {
		for _, signature := range parts[signed:] {
			decoded, err := hex.DecodeString(signature)

			valid = valid || (err == nil && hmac.Equal(decoded, seal(key, content)))
		}
	}

	agent, first := uuid.Parse(parts[2])
	connection, second := uuid.Parse(parts[3])

	if !valid || first != nil || second != nil || !exchange.spend(content) {
		return uuid.Nil, uuid.Nil, refused
	}

	return agent, connection, nil
}

// spend returns false for a signature that was used before. Only valid ones are remembered, and only while they last.
func (exchange *Exchange) spend(content string) bool {
	exchange.mutex.Lock()

	defer exchange.mutex.Unlock()

	now := time.Now()

	for known, until := range exchange.spent {
		if now.After(until) {
			delete(exchange.spent, known)
		}
	}

	if _, used := exchange.spent[content]; used {
		return false
	}

	exchange.spent[content] = now.Add(2 * replicaValidity)

	return true
}

// derive returns a key for this purpose from each master key.
func (exchange *Exchange) derive() ([][]byte, error) {
	masters, err := exchange.masters()

	if err != nil {
		return nil, fmt.Errorf("read master keys: %w", err)
	}

	keys := make([][]byte, len(masters))

	for index, master := range masters {
		keys[index] = seal(master, replicaPurpose)
	}

	return keys, nil
}

func seal(key []byte, content string) []byte {
	hash := hmac.New(sha256.New, key)

	hash.Write([]byte(content))

	return hash.Sum(nil)
}
