package responseswebsocket

import (
	"context"
	"encoding/json"
	"sort"
	"sync"

	"github.com/coder/websocket"

	"github.com/madou1217/ai_home/internal/adapters/codex/responsesitem"
)

const maxStatelessContextBytes = 32 * 1024 * 1024

// statelessConnection expands incremental continuations before forwarding them.
//
// Responses WebSockets may carry previous_response_id without the upstream
// retaining that response (store:false), and pooled accounts switch between
// upstreams at any reconnect. Relying on upstream persistence then fails with
// previous_response_id errors the client cannot repair. The connection keeps the
// last turn and the Dialer's shared journal covers every other turn of the same
// process, so a continuation from an earlier connection or another account is
// forwarded as a complete stateless request instead.
type statelessConnection struct {
	Connection
	journal      *responseJournal
	mu           sync.Mutex
	lastID       string
	lastInput    []json.RawMessage
	pendingInput []json.RawMessage
	pendingValid bool
	// pendingAmbiguous 表示上一轮尚未结束时又收到新的 response.create
	// （Codex pipelining）。此时无法把输入与 completed 帧一一对应，跳过
	// journal/lastInput，避免把错误的上下文用于后续续接展开。
	pendingAmbiguous bool
	pendingOutput    map[int]json.RawMessage
	outputBytes      int
}

func (connection *statelessConnection) Write(ctx context.Context, kind websocket.MessageType, payload []byte) error {
	if kind == websocket.MessageText {
		payload = connection.prepare(ctx, payload)
	}
	return connection.Connection.Write(ctx, kind, payload)
}

func (connection *statelessConnection) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	kind, payload, err := connection.Connection.Read(ctx)
	if err == nil && kind == websocket.MessageText {
		connection.observe(payload)
	}
	return kind, payload, err
}

func (connection *statelessConnection) prepare(ctx context.Context, payload []byte) []byte {
	var frame map[string]json.RawMessage
	if json.Unmarshal(payload, &frame) != nil || string(frame["type"]) != `"response.create"` {
		return payload
	}
	connection.mu.Lock()
	defer connection.mu.Unlock()
	if connection.pendingValid {
		connection.pendingAmbiguous = true
	}
	connection.pendingInput, connection.pendingValid = nil, false
	connection.pendingOutput, connection.outputBytes = nil, 0
	input, ok := statelessInput(frame["input"])
	if !ok {
		return payload
	}
	var previous string
	_ = json.Unmarshal(frame["previous_response_id"], &previous)
	if previous != "" {
		contextItems, found, sameConnection := connection.continuationContext(ctx, previous)
		if found {
			expanded := make([]json.RawMessage, 0, len(contextItems)+len(input))
			expanded = append(expanded, contextItems...)
			expanded = append(expanded, input...)
			// 展开后的请求是 store:false 的无状态请求：item.id 不可依赖上游存储；
			// 同连接续接一定在同一账号，可保留加密推理连续性；跨连接/换号必须剥掉
			// encrypted_content。合法的成对 tool_search_*/local_shell_* 与 web_search_call
			// 均完整保留，只修剪孤立半边项。
			expanded = stripForeignState(expanded, !sameConnection)
			if encoded, err := json.Marshal(expanded); err == nil && len(encoded) <= maxStatelessContextBytes {
				frame["input"] = encoded
				delete(frame, "previous_response_id")
				// 展开后的请求自带完整上下文，不需要（也不能）让上游再持久化续接。
				frame["store"] = json.RawMessage("false")
				if prepared, err := json.Marshal(frame); err == nil && len(prepared) <= maxStatelessContextBytes {
					payload = prepared
					input = expanded
				}
			}
		} else if isStoreDisabled(frame["store"]) {
			// 未命中上下文但显式 store:false：上游必然无法解析该引用，剥掉引用并按
			// 无状态语义清洗输入，避免带着必然 404 的 previous_response_id 发出。
			delete(frame, "previous_response_id")
			sanitized := stripForeignState(input, true)
			if encoded, err := json.Marshal(sanitized); err == nil && len(encoded) <= maxStatelessContextBytes {
				frame["input"] = encoded
				input = sanitized
			}
			if prepared, err := json.Marshal(frame); err == nil && len(prepared) <= maxStatelessContextBytes {
				payload = prepared
			}
		}
		// store!=false 且未知 ID 不凭空补上下文：保持原帧，让上游给出真实终态。
	}
	if statelessInputSize(input) <= maxStatelessContextBytes {
		connection.pendingInput, connection.pendingValid = input, true
	}
	return payload
}

// continuationContext 先看本连接上一轮，再看 Dialer 的进程级日志。
//
// 日志覆盖换号、重连和另一条连接上的同会话续接；两者都未命中时不能发明上下文。
func (connection *statelessConnection) continuationContext(ctx context.Context, previous string) ([]json.RawMessage, bool, bool) {
	if connection.lastID == previous && connection.lastInput != nil {
		return connection.lastInput, true, true
	}
	if connection.journal == nil {
		return nil, false, false
	}
	items, found := connection.journal.Lookup(ctx, previous)
	return items, found, false
}

// stripForeignState 按无状态续接语义清理展开后的历史项。
//
// 展开后的请求可能落到另一个账号：item.id 属于原账号的响应存储，跨账号的加密推理
// 也无法解密；调用与结果的配对使用 call_id，不依赖 item.id。合法成对的
// tool_search_call/output、local_shell_call/output 与已完成 web_search_call 保留，
// 仅修剪残缺孤立项。
func stripForeignState(items []json.RawMessage, dropEncryptedReasoning bool) []json.RawMessage {
	cleaned, _ := responsesitem.SanitizeInputItems(items, responsesitem.SanitizeOptions{
		DropAllIDs:             true,
		DropEncryptedReasoning: dropEncryptedReasoning,
		PruneOrphanPairs:       true,
	})
	return cleaned
}

func isStoreDisabled(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var store bool
	return json.Unmarshal(raw, &store) == nil && !store
}

func (connection *statelessConnection) observe(payload []byte) {
	var event struct {
		Type        string          `json:"type"`
		OutputIndex int             `json:"output_index"`
		Item        json.RawMessage `json:"item"`
		Response    struct {
			ID     string            `json:"id"`
			Output []json.RawMessage `json:"output"`
		} `json:"response"`
	}
	if json.Unmarshal(payload, &event) != nil {
		return
	}
	switch event.Type {
	case "response.output_item.done", "response.completed", "response.failed", "response.incomplete", "error":
	default:
		return
	}
	connection.mu.Lock()
	defer connection.mu.Unlock()
	if event.Type == "response.output_item.done" {
		if !connection.pendingValid || event.OutputIndex < 0 || len(event.Item) == 0 || string(event.Item) == "null" {
			return
		}
		if connection.pendingOutput == nil {
			connection.pendingOutput = make(map[int]json.RawMessage)
		}
		connection.outputBytes += len(event.Item) - len(connection.pendingOutput[event.OutputIndex])
		if connection.outputBytes > maxStatelessContextBytes {
			connection.pendingOutput, connection.pendingValid = nil, false
			return
		}
		connection.pendingOutput[event.OutputIndex] = event.Item
		return
	}
	defer func() {
		connection.pendingInput, connection.pendingValid = nil, false
		connection.pendingOutput, connection.outputBytes = nil, 0
	}()
	if event.Type != "response.completed" {
		return
	}
	connection.lastID, connection.lastInput = "", nil
	if !connection.pendingValid || event.Response.ID == "" {
		return
	}
	// Codex's Responses Lite stream ends with output:[] even after emitting
	// completed tool items. Those items are the authoritative full outputs.
	if len(event.Response.Output) == 0 && len(connection.pendingOutput) > 0 {
		indices := make([]int, 0, len(connection.pendingOutput))
		for index := range connection.pendingOutput {
			indices = append(indices, index)
		}
		sort.Ints(indices)
		for _, index := range indices {
			event.Response.Output = append(event.Response.Output, connection.pendingOutput[index])
		}
	}
	items := make([]json.RawMessage, 0, len(connection.pendingInput)+len(event.Response.Output))
	items = append(items, connection.pendingInput...)
	items = append(items, event.Response.Output...)
	// 进程级日志跨连接共享：换号或重连后的续接仍能展开为完整上下文。
	// pipelined 轮次无法把输入与终态对应，宁可不记也不写错上下文。
	if connection.pendingAmbiguous {
		return
	}
	if connection.journal != nil {
		connection.journal.Store(event.Response.ID, items)
	}
	if statelessInputSize(items) > maxStatelessContextBytes {
		return
	}
	connection.lastID = event.Response.ID
	connection.lastInput = items
}

func statelessInput(raw json.RawMessage) ([]json.RawMessage, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return []json.RawMessage{}, true
	}
	var input []json.RawMessage
	if json.Unmarshal(raw, &input) == nil {
		return input, true
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return nil, false
	}
	item, _ := json.Marshal(map[string]string{"role": "user", "content": text})
	return []json.RawMessage{item}, true
}

func statelessInputSize(input []json.RawMessage) int {
	size := 2
	for _, item := range input {
		size += len(item) + 1
	}
	return size
}
