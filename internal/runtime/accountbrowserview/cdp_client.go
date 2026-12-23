package accountbrowserview

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"
)

// cdpClient multiplexes command responses and page events on one DevTools
// connection. The page screencast is event-driven, so a synchronous
// request/response connection (cdpSession) would discard frames while a
// command is in flight.
type cdpClient struct {
	conn    *websocket.Conn
	writeMu sync.Mutex // Chromium requires one writer at a time.
	mu      sync.Mutex // guards nextID/pending.
	nextID  int64
	pending map[int64]chan cdpReply
	closed  chan struct{}
	once    sync.Once
}

func httpClientNoProxy() *http.Client {
	return &http.Client{Transport: &http.Transport{Proxy: nil}}
}

type cdpReply struct {
	result json.RawMessage
	err    error
}

func dialCDPClient(ctx context.Context, targetURL string) (*cdpClient, error) {
	client := httpClientNoProxy()
	conn, _, err := websocket.Dial(ctx, targetURL, &websocket.DialOptions{
		HTTPClient:      client,
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return nil, errors.New("devtools connection failed")
	}
	// Screencast frames and screenshots arrive as base64 in one WebSocket
	// message; coder/websocket defaults to 32 KiB.
	conn.SetReadLimit(8 * 1024 * 1024)
	c := &cdpClient{
		conn:    conn,
		pending: make(map[int64]chan cdpReply),
		closed:  make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

func (c *cdpClient) readLoop() {
	defer c.once.Do(func() {
		close(c.closed)
		c.mu.Lock()
		for id, ch := range c.pending {
			delete(c.pending, id)
			close(ch)
		}
		c.mu.Unlock()
	})
	for {
		_, raw, err := c.conn.Read(context.Background())
		if err != nil {
			return
		}
		var envelope struct {
			ID     int64           `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(raw, &envelope) != nil {
			continue
		}
		if envelope.ID != 0 {
			c.mu.Lock()
			ch := c.pending[envelope.ID]
			delete(c.pending, envelope.ID)
			c.mu.Unlock()
			if ch == nil {
				continue
			}
			if len(envelope.Error) > 0 && string(envelope.Error) != "null" {
				ch <- cdpReply{err: errors.New("devtools command rejected")}
			} else {
				ch <- cdpReply{result: envelope.Result}
			}
			continue
		}
	}
}

func (c *cdpClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := atomic.AddInt64(&c.nextID, 1)
	ch := make(chan cdpReply, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	request := map[string]any{"id": id, "method": method}
	if params != nil {
		request["params"] = params
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	c.writeMu.Lock()
	err = c.conn.Write(ctx, websocket.MessageText, raw)
	c.writeMu.Unlock()
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	select {
	case reply, ok := <-ch:
		if !ok {
			return nil, errors.New("devtools connection closed")
		}
		return reply.result, reply.err
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	case <-c.closed:
		return nil, errors.New("devtools connection closed")
	}
}

func (c *cdpClient) close() {
	c.once.Do(func() { close(c.closed) })
	_ = c.conn.CloseNow()
}
