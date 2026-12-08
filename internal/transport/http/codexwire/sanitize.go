package codexwire

import (
	"encoding/json"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/codex/responsesitem"
)

// SanitizeOptions 控制原生请求透传前的定点清洗边界。
type SanitizeOptions struct {
	// PreservePreviousResponseID 为 true 时不提前删掉 store:false 帧上的
	// previous_response_id，留给下游 statelessConnection 先按 journal/持久上下文
	// 展开完整历史再做无状态清洗。
	PreservePreviousResponseID bool
	// DropEncryptedReasoning 控制是否剥离 reasoning.encrypted_content。
	// 多账号池或来源账号未确认时应为 true；确认同账号续接时可为 false。
	DropEncryptedReasoning bool
}

// SanitizeRequestPayload 在把客户端请求转发给上游前，剥掉上游无法解析的引用。
//
// 与 Node 的 convertOpenAIResponsesToCodexPayload 同一口径：
//  1. store:false 时上游不持久化任何 item，previous_response_id、item_reference
//     与所有 item id 都无法在 store 中解析，透传必然 404/400；
//  2. 即使 store:true，item.id 的前缀也必须与 item.type 匹配（custom_tool_call 只接受
//     ctc_），否则上游 400 invalid_id_prefix；
//  3. reasoning.encrypted_content 只能用生成它的账号私钥解密，换号必然 400
//     invalid_encrypted_content；
//  4. 合法的成对 tool_search_call/output、local_shell_call/output 与已完成
//     web_search_call 必须保留，仅在完整无状态历史（无 previous_response_id）中修剪
//     残缺的孤立半边项，避免剥掉客户端工具发现结果导致死循环。
//
// HTTP 与 WebSocket 两条入站路径都过这一层。解析失败原样返回——这是透传路径，
// 清洗不能打坏正常请求。
func SanitizeRequestPayload(payload []byte) []byte {
	return SanitizeRequestPayloadWithOptions(payload, SanitizeOptions{
		DropEncryptedReasoning: true,
	})
}

// SanitizeRequestPayloadWithOptions 允许调用方按连接/账号上下文精细控制清洗范围。
func SanitizeRequestPayloadWithOptions(payload []byte, options SanitizeOptions) []byte {
	if len(payload) == 0 {
		return payload
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(payload, &root); err != nil {
		return payload
	}
	changed := false
	storeDisabled := false
	if raw, found := root["store"]; found {
		var store bool
		if err := json.Unmarshal(raw, &store); err == nil && !store {
			storeDisabled = true
		}
	}
	if storeDisabled && !options.PreservePreviousResponseID {
		if _, found := root["previous_response_id"]; found {
			delete(root, "previous_response_id")
			changed = true
		}
	}
	hasPrevious := false
	if raw, found := root["previous_response_id"]; found {
		var previous string
		if json.Unmarshal(raw, &previous) == nil && strings.TrimSpace(previous) != "" {
			hasPrevious = true
		}
	}
	if rawInput, found := root["input"]; found {
		inputOptions := responsesitem.SanitizeOptions{
			DropAllIDs:             storeDisabled && !hasPrevious,
			DropEncryptedReasoning: options.DropEncryptedReasoning,
			PruneOrphanPairs:       !hasPrevious,
		}
		if sanitized, inputChanged := sanitizeInput(rawInput, inputOptions); inputChanged {
			root["input"] = sanitized
			changed = true
		}
	}
	if !changed {
		return payload
	}
	encoded, err := json.Marshal(root)
	if err != nil {
		return payload
	}
	return encoded
}

func sanitizeInput(raw json.RawMessage, options responsesitem.SanitizeOptions) (json.RawMessage, bool) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return raw, false
	}
	kept, changed := responsesitem.SanitizeInputItems(items, options)
	if !changed {
		return raw, false
	}
	encoded, err := json.Marshal(kept)
	if err != nil {
		return raw, false
	}
	return encoded, true
}
