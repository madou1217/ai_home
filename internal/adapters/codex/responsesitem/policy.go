// Package responsesitem 定义 Codex Responses 原生透传与续接展开共用的输入项清洗规则。
//
// 原则：relay 必须忠实保留上游支持的合法对话项（含成对的 tool_search_call /
// tool_search_output、成对的 local_shell_call / local_shell_call_output 与已完成
// 的 web_search_call），不能一刀切整类删除——否则 Codex 延迟发现的工具定义
// （仅随 tool_search_output 下发）会被网关吞掉，导致模型无限重复 tool_search。
//
// 只剥离/修剪确已验证会导致上游 400 的失效状态：
//  1. store:false 或无状态展开时不可解析的 item_reference 与 item.id；
//  2. item.id 前缀与 item.type 冲突（避免 invalid_id_prefix）；
//  3. 跨账号无法解密的 reasoning.encrypted_content；
//  4. 完整无状态输入（无 previous_response_id）里残缺的半边配对项
//     （孤立的 tool_search_call/output、local_shell_call/output，或中断遗留的
//     未完成 web_search_call）。
package responsesitem

import (
	"encoding/json"
	"strings"
)

// itemIDPrefixByType 是 Responses 输入项类型与 id 前缀的对应关系（与上游按类型校验一致）。
var itemIDPrefixByType = map[string]string{
	"message":                 "msg_",
	"reasoning":               "rs_",
	"function_call":           "fc_",
	"function_call_output":    "fco_",
	"custom_tool_call":        "ctc_",
	"custom_tool_call_output": "ctco_",
	"tool_search_call":        "tsc_",
	"tool_search_output":      "tso_",
	"web_search_call":         "ws_",
}

// SanitizeOptions 控制输入项清洗的边界条件，避免在不同透传场景下做一刀切裁剪。
type SanitizeOptions struct {
	// DropAllIDs 表示当前请求按无状态语义发送（store:false 或展开后的续接请求）：
	// 剥离全部 item.id 以及无法在无状态模式下解析的 item_reference。
	DropAllIDs bool
	// DropEncryptedReasoning 表示当前请求可能落在与历史不同的上游账号上，
	// 需剥离无法跨账号解密的 reasoning.encrypted_content。
	DropEncryptedReasoning bool
	// PruneOrphanPairs 表示 items 已是完整历史（不再携带 previous_response_id）：
	// 修剪因中断/截断遗留的半边 tool_search_* / local_shell_* 及未完成 web_search_call。
	// 若仍携带 previous_response_id（增量帧），调用端位于前序响应里，严禁误删。
	PruneOrphanPairs bool
}

// SanitizeInputItems 按选项清洗 Responses input 项数组；未改动时原样返回输入切片。
func SanitizeInputItems(items []json.RawMessage, options SanitizeOptions) ([]json.RawMessage, bool) {
	if len(items) == 0 {
		return items, false
	}

	var (
		toolSearchCalls   map[string]bool
		toolSearchOutputs map[string]bool
		localShellCalls   map[string]bool
		localShellOutputs map[string]bool
	)
	if options.PruneOrphanPairs {
		toolSearchCalls = make(map[string]bool)
		toolSearchOutputs = make(map[string]bool)
		localShellCalls = make(map[string]bool)
		localShellOutputs = make(map[string]bool)
		for _, item := range items {
			itemType, callID, _ := inspectItemHeader(item)
			if callID == "" {
				continue
			}
			switch itemType {
			case "tool_search_call":
				toolSearchCalls[callID] = true
			case "tool_search_output":
				toolSearchOutputs[callID] = true
			case "local_shell_call":
				localShellCalls[callID] = true
			case "local_shell_call_output":
				localShellOutputs[callID] = true
			}
		}
	}

	changed := false
	kept := make([]json.RawMessage, 0, len(items))
	for _, item := range items {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(item, &fields); err != nil {
			kept = append(kept, item)
			continue
		}
		itemType := unmarshalTrimmedString(fields["type"])
		if options.DropAllIDs && itemType == "item_reference" {
			changed = true
			continue
		}
		if options.PruneOrphanPairs {
			if shouldPruneOrphanItem(itemType, fields, toolSearchCalls, toolSearchOutputs, localShellCalls, localShellOutputs) {
				changed = true
				continue
			}
		}

		itemChanged := false
		expectedPrefix := itemIDPrefixByType[itemType]
		if value, found := fields["id"]; found {
			id := unmarshalTrimmedString(value)
			if id != "" && (options.DropAllIDs || (expectedPrefix != "" && !strings.HasPrefix(id, expectedPrefix))) {
				delete(fields, "id")
				itemChanged = true
			}
		}
		if options.DropEncryptedReasoning && itemType == "reasoning" {
			if _, found := fields["encrypted_content"]; found {
				delete(fields, "encrypted_content")
				itemChanged = true
			}
		}
		if !itemChanged {
			kept = append(kept, item)
			continue
		}
		encoded, err := json.Marshal(fields)
		if err != nil {
			kept = append(kept, item)
			continue
		}
		kept = append(kept, encoded)
		changed = true
	}
	if !changed {
		return items, false
	}
	return kept, true
}

func shouldPruneOrphanItem(
	itemType string,
	fields map[string]json.RawMessage,
	toolSearchCalls map[string]bool,
	toolSearchOutputs map[string]bool,
	localShellCalls map[string]bool,
	localShellOutputs map[string]bool,
) bool {
	switch itemType {
	case "tool_search_call":
		callID := unmarshalTrimmedString(fields["call_id"])
		return callID == "" || !toolSearchOutputs[callID]
	case "tool_search_output":
		callID := unmarshalTrimmedString(fields["call_id"])
		return callID == "" || !toolSearchCalls[callID]
	case "local_shell_call":
		callID := unmarshalTrimmedString(fields["call_id"])
		return callID == "" || !localShellOutputs[callID]
	case "local_shell_call_output":
		callID := unmarshalTrimmedString(fields["call_id"])
		return callID == "" || !localShellCalls[callID]
	case "web_search_call":
		switch strings.ToLower(unmarshalTrimmedString(fields["status"])) {
		case "in_progress", "searching", "incomplete":
			return true
		}
	}
	return false
}

func inspectItemHeader(raw json.RawMessage) (itemType string, callID string, ok bool) {
	var header struct {
		Type   string `json:"type"`
		CallID string `json:"call_id"`
	}
	if json.Unmarshal(raw, &header) != nil {
		return "", "", false
	}
	return strings.TrimSpace(header.Type), strings.TrimSpace(header.CallID), true
}

func unmarshalTrimmedString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return strings.TrimSpace(value)
}
