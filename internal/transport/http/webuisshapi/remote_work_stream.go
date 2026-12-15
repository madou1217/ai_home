package webuisshapi

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"sync"
	"time"
)

type workToolCall func(context.Context, string, map[string]any) map[string]any

type workRequest struct {
	id      any
	message map[string]any
	ctx     context.Context
	cancel  context.CancelFunc
}

// Keep reading cancellation and EOF while a tool waits on SSH. A single
// worker preserves tool order (including edits); never queue an unbounded
// number of commands in the Go host. A lost shim owns no further work.
func serveWorkStream(parent context.Context, conn net.Conn, scanner *bufio.Scanner, call workToolCall) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var pending sync.Map
	queue := make(chan workRequest, 8)
	// A full queue must not drop another request's write receipt. The reader
	// may send a rejection while the worker waits on SSH; serialize frames.
	encoder := json.NewEncoder(conn)
	var writeMu sync.Mutex
	write := func(reply map[string]any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return encoder.Encode(reply)
	}
	go func() {
		defer conn.Close()
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case req := <-queue:
				var reply map[string]any
				if req.ctx.Err() == nil {
					reply = req.run(call)
				}
				pending.Delete(req.id)
				send := reply != nil && req.ctx.Err() == nil
				req.cancel()
				if send && write(reply) != nil {
					return
				}
			}
		}
	}()
	for scanner.Scan() {
		var message map[string]any
		if json.Unmarshal(scanner.Bytes(), &message) != nil {
			continue
		}
		if message["method"] == "notifications/cancelled" {
			params, _ := message["params"].(map[string]any)
			if id := params["requestId"]; validWorkID(id) {
				if stop, ok := pending.Load(id); ok {
					stop.(context.CancelFunc)()
				}
			}
			continue
		}
		id := message["id"]
		if !validWorkID(id) {
			continue
		}
		request, stop := context.WithCancel(ctx)
		if _, duplicate := pending.LoadOrStore(id, stop); duplicate {
			// Never run a duplicate or issue a second reply for the same ID.
			stop()
			continue
		}
		select {
		case queue <- workRequest{id, message, request, stop}:
		default:
			pending.Delete(id)
			stop()
			rejected := map[string]any{"code": -32000, "message": "远程工具队列已满，本次请求未执行"}
			if write(map[string]any{"jsonrpc": "2.0", "id": id, "error": rejected}) != nil {
				return
			}
		}
	}
}

func validWorkID(id any) bool {
	switch id.(type) {
	case string, float64:
		return true
	}
	return false
}

func (req workRequest) run(call workToolCall) map[string]any {
	if req.message["method"] != "tools/call" {
		return handleRemoteToolsMessage(req.message, remoteToolsLaunchContext{})
	}
	params, _ := req.message["params"].(map[string]any)
	name, _ := params["name"].(string)
	args, _ := params["arguments"].(map[string]any)
	return remoteToolsReply(req.id, call(req.ctx, name, args))
}
