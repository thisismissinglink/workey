package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	cdpMaxReadSize  = 4 << 20 // 4 MiB
	cdpWriteTimeout = 2 * time.Second
)

type cdpMessage struct {
	ID        int             `json:"id"`
	Method    string          `json:"method,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Params    any             `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// CommandError describes a protocol-level error returned by Chrome DevTools Protocol.
type CommandError struct {
	Method  string
	Code    int
	Message string
}

// Error returns a concise description of the failed CDP command.
func (e *CommandError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("CDP %s failed (%d): %s", e.Method, e.Code, e.Message)
	}
	return fmt.Sprintf("CDP %s failed (%d)", e.Method, e.Code)
}

// cdp multiplexes CDP JSON-RPC commands over a single persistent WebSocket
// connection using one read goroutine and serialized writes.
type cdp struct {
	ws      *websocket.Conn
	writers chan struct{}
	done    chan struct{}
	once    sync.Once
	err     error // Always set before closing done.

	mu      sync.Mutex
	id      int
	pending map[int]chan cdpMessage
}

func newCDP(ws *websocket.Conn) *cdp {
	ws.SetReadLimit(cdpMaxReadSize)
	c := &cdp{
		ws:      ws,
		writers: make(chan struct{}, 1),
		done:    make(chan struct{}),
		pending: make(map[int]chan cdpMessage),
	}
	go c.readLoop()
	return c
}

func (c *cdp) Close() error {
	c.stop(errClosed)
	return nil
}

func (c *cdp) stop(err error) {
	c.once.Do(func() {
		if errors.Is(err, ErrUnavailable) {
			c.err = err
		} else {
			c.err = fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		_ = c.ws.Close()
		close(c.done)
	})
}

func (c *cdp) alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func (c *cdp) readLoop() {
	for {
		var reply cdpMessage
		if err := c.ws.ReadJSON(&reply); err != nil {
			c.stop(err)
			return
		}
		if reply.ID == 0 {
			continue // Ignore unsolicited CDP events.
		}
		c.mu.Lock()
		waiter := c.pending[reply.ID]
		delete(c.pending, reply.ID)
		if waiter != nil {
			waiter <- reply
		}
		c.mu.Unlock()
	}
}

func (c *cdp) call(ctx context.Context, sessionID, method string, params, result any) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.err
	case c.writers <- struct{}{}:
	}
	if err := ctx.Err(); err != nil {
		<-c.writers
		return err
	}

	waiter := make(chan cdpMessage, 1)
	c.mu.Lock()
	c.id++
	id := c.id
	c.pending[id] = waiter
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	// Bound transport writes independently of per-operation context deadlines.
	_ = c.ws.SetWriteDeadline(time.Now().Add(cdpWriteTimeout))
	err := c.ws.WriteJSON(cdpMessage{
		ID:        id,
		Method:    method,
		SessionID: sessionID,
		Params:    params,
	})
	<-c.writers
	if err != nil {
		c.stop(err)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return c.err
	}

	select {
	case reply := <-waiter:
		return decodeCDPReply(method, reply, result)
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		// Deliver an already-buffered reply if the socket closed right after sending it.
		select {
		case reply := <-waiter:
			return decodeCDPReply(method, reply, result)
		default:
			return c.err
		}
	}
}

func decodeCDPReply(method string, reply cdpMessage, result any) error {
	if reply.Error != nil {
		return &CommandError{
			Method:  method,
			Code:    reply.Error.Code,
			Message: reply.Error.Message,
		}
	}
	if result != nil && len(reply.Result) > 0 {
		if err := json.Unmarshal(reply.Result, result); err != nil {
			return fmt.Errorf("decode CDP %s result: %w", method, err)
		}
	}
	return nil
}
