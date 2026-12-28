package openairesponses

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/internal/adapters/clientprotocol/decodediag"
)

// decodedInput 保存消息以及精确工具调用和结果 ID，用于 continuation 配对。
type decodedInput struct {
	messages    []inference.Message
	toolCalls   map[string]struct{}
	toolResults []string
	// freeformTools 还原不带 namespace 的 custom_tool_call 身份。
	freeformTools freeformToolIndex
}

// decodeInput 解析 Responses 字符串简写或输入项数组。
func decodeInput(raw json.RawMessage, freeformTools freeformToolIndex) (decodedInput, error) {
	if !hasJSONValue(raw) {
		return decodedInput{}, invalidField("input")
	}
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, `"`) {
		return decodeStringInput(raw)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || len(items) == 0 {
		return decodedInput{}, invalidField("input")
	}
	output := decodedInput{
		messages:      make([]inference.Message, 0, len(items)),
		toolCalls:     make(map[string]struct{}),
		freeformTools: freeformTools,
	}
	for index, item := range items {
		if err := output.appendItem(item, fmt.Sprintf("input[%d]", index)); err != nil {
			return decodedInput{}, err
		}
	}
	return output, nil
}

// decodeStringInput 将 Responses 文本简写转换为 User 消息。
func decodeStringInput(raw json.RawMessage) (decodedInput, error) {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return decodedInput{}, invalidField("input")
	}
	content, err := inference.NewTextContent(inference.SanitizeBodyText(text))
	if err != nil {
		return decodedInput{}, invalidField("input")
	}
	message, err := inference.NewMessage(inference.RoleUser, content)
	if err != nil {
		return decodedInput{}, invalidField("input")
	}
	return decodedInput{
		messages:  []inference.Message{message},
		toolCalls: make(map[string]struct{}),
	}, nil
}

// appendItem 根据输入项 type 选择单一 Decoder 并记录工具配对证据。
// skippedInputItemTypes 是“只存在于 Codex 历史、不会影响下一轮生成”的辅助项。
var skippedInputItemTypes = map[string]bool{
	"tool_search_call":        true,
	"tool_search_output":      true,
	"local_shell_call":        true,
	"local_shell_call_output": true,
	"web_search_call":         true,
	// remote compaction 项只对生成它的 OpenAI 后端有意义（encrypted_content 不透明），
	// Canonical 无法投影；跳过而不是整轮 400。
	"compaction":         true,
	"compaction_summary": true,
	// configuration_update 记录会话中途改过推理强度（如 {"reasoning":{"effort":"max"}}），
	// 当前强度已在请求体 reasoning.effort 里重新下发；作为历史项跳过，
	// 否则 resume 长会话会在 input[n] 整轮 400 invalid_request。
	"configuration_update": true,
}

func (output *decodedInput) appendItem(raw json.RawMessage, field string) error {
	header, err := decodeHeader[inputItemHeaderDTO](raw, field)
	if err != nil {
		return err
	}
	switch {
	case header.Type == "" && header.Role != "", header.Type == "message":
		message, decodeErr := decodeMessageItem(raw, field)
		if errors.Is(decodeErr, errSkipInputItem) {
			return nil
		}
		if decodeErr != nil {
			return inputItemError(decodeErr, field, header.Type)
		}
		output.messages = append(output.messages, message)
		return nil
	case header.Type == "function_call":
		message, callID, decodeErr := decodeFunctionCall(raw, field)
		if decodeErr != nil {
			return inputItemError(decodeErr, field, header.Type)
		}
		if _, exists := output.toolCalls[callID]; exists {
			return invalidField(field + ".call_id")
		}
		output.toolCalls[callID] = struct{}{}
		output.messages = append(output.messages, message)
		return nil
	case header.Type == "function_call_output":
		message, callID, decodeErr := decodeFunctionCallOutput(raw, field)
		if decodeErr != nil {
			return inputItemError(decodeErr, field, header.Type)
		}
		if callID != "" {
			output.toolResults = append(output.toolResults, callID)
		}
		output.messages = append(output.messages, message)
		return nil
	case header.Type == "reasoning":
		message, decodeErr := decodeReasoningItem(raw, field)
		if errors.Is(decodeErr, errSkipInputItem) {
			return nil
		}
		if decodeErr != nil {
			return inputItemError(decodeErr, field, header.Type)
		}
		output.messages = append(output.messages, message)
		return nil
	case header.Type == "additional_tools":
		// 已由 collectAdditionalTools 严格解码为工具定义，不产生 Canonical 消息。
		return nil
	case header.Type == "custom_tool_call":
		message, callID, decodeErr := decodeCustomToolCall(raw, field, output.freeformTools)
		if decodeErr != nil {
			return inputItemError(decodeErr, field, header.Type)
		}
		if _, exists := output.toolCalls[callID]; exists {
			return invalidField(field + ".call_id")
		}
		output.toolCalls[callID] = struct{}{}
		output.messages = append(output.messages, message)
		return nil
	case header.Type == "custom_tool_call_output":
		message, callID, decodeErr := decodeCustomToolCallOutput(raw, field)
		if decodeErr != nil {
			return inputItemError(decodeErr, field, header.Type)
		}
		if callID != "" {
			output.toolResults = append(output.toolResults, callID)
		}
		output.messages = append(output.messages, message)
		return nil
	case skippedInputItemTypes[header.Type]:
		// Canonical 跨 Provider 路径没有原生的 tool_search / local_shell / web_search_call
		// 消息类型：tool_search_output 中发现的工具定义已由 collectToolSearchOutputTools
		// 合并到 Canonical.Tools，这里跳过纯辅助消息外壳以免整轮 400。
		// （Codex 原生 relay 不走此分支，成对项由 responsesitem.SanitizeInputItems 完整保留。）
		return nil
	default:
		return invalidField(decodediag.Discriminator(field+".type", header.Type))
	}
}

// externalToolCallIDs 返回由明确 continuation 承担的请求外调用 ID。
func (output decodedInput) externalToolCallIDs(hasContinuation bool) []string {
	if !hasContinuation {
		return nil
	}
	external := make([]string, 0, len(output.toolResults))
	for _, callID := range output.toolResults {
		if _, exists := output.toolCalls[callID]; !exists {
			external = append(external, callID)
		}
	}
	return external
}

// decodeMessageItem 解析一个 Responses message 输入项。
func decodeMessageItem(raw json.RawMessage, field string) (inference.Message, error) {
	wireMessage, err := decodeStrict[messageDTO](raw, field)
	if err != nil {
		return inference.Message{}, err
	}
	if wireMessage.Type != "" && wireMessage.Type != "message" {
		return inference.Message{}, invalidField(field + ".type")
	}
	if wireMessage.Status != "" && wireMessage.Status != "completed" {
		return inference.Message{}, invalidField(field + ".status")
	}
	role, err := decodeRole(wireMessage.Role, field+".role")
	if err != nil {
		return inference.Message{}, err
	}
	contents, err := decodeMessageContents(wireMessage.Content, field+".content")
	if err != nil {
		return inference.Message{}, err
	}
	if len(contents) == 0 {
		// 模型在工具调用前可能只输出 "\n" 之类的空白 commentary 块；渲染回放时不能整轮 400。
		return inference.Message{}, errSkipInputItem
	}
	if wireMessage.Phase == "" {
		message, messageErr := inference.NewMessage(role, contents...)
		if messageErr != nil {
			return inference.Message{}, invalidField(field)
		}
		return message, nil
	}
	phase, err := decodeMessagePhase(wireMessage.Phase, field+".phase")
	if err != nil {
		return inference.Message{}, err
	}
	message, messageErr := inference.NewPhasedMessage(role, phase, contents...)
	if messageErr != nil {
		return inference.Message{}, invalidField(field)
	}
	return message, nil
}

// decodeRole 将 Responses 角色映射为 Canonical Role。
func decodeRole(value string, field string) (inference.Role, error) {
	role := inference.Role(value)
	if !role.IsValid() {
		return "", invalidField(field)
	}
	return role, nil
}

// decodeMessagePhase 将 Responses assistant phase 映射为 Canonical 阶段。
func decodeMessagePhase(value string, field string) (inference.MessagePhase, error) {
	phase := inference.MessagePhase(value)
	if !phase.IsValid() {
		return "", invalidField(field)
	}
	return phase, nil
}

// decodeMessageContents 解析字符串简写或类型化内容块数组。
func decodeMessageContents(raw json.RawMessage, field string) ([]inference.Content, error) {
	if !hasJSONValue(raw) {
		return nil, invalidField(field)
	}
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, `"`) {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, invalidField(field)
		}
		if strings.TrimSpace(text) == "" {
			return nil, nil
		}
		content, err := inference.NewTextContent(inference.SanitizeBodyText(text))
		if err != nil {
			return nil, invalidField(field)
		}
		return []inference.Content{content}, nil
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(raw, &blocks); err != nil || len(blocks) == 0 {
		return nil, invalidField(field)
	}
	contents := make([]inference.Content, 0, len(blocks))
	for index, block := range blocks {
		content, err := decodeContentBlock(block, fmt.Sprintf("%s[%d]", field, index))
		if errors.Is(err, errBlankTextContent) {
			continue
		}
		if err != nil {
			return nil, err
		}
		contents = append(contents, content)
	}
	return contents, nil
}

// decodeContentBlock 根据内容 type 选择文本、拒绝、图片或文档 Decoder。
func decodeContentBlock(raw json.RawMessage, field string) (inference.Content, error) {
	header, err := decodeHeader[contentHeaderDTO](raw, field)
	if err != nil {
		return nil, err
	}
	switch header.Type {
	case "input_text", "output_text":
		return decodeTextContent(raw, field)
	case "refusal":
		return decodeRefusalContent(raw, field)
	case "input_image":
		return decodeImageContent(raw, field)
	case "input_file":
		return decodeFileContent(raw, field)
	default:
		return nil, invalidField(field + ".type")
	}
}

// decodeTextContent 解析 input_text 或 output_text，并显式拒绝未建模元数据。
func decodeTextContent(raw json.RawMessage, field string) (inference.Content, error) {
	wireContent, err := decodeStrict[textContentDTO](raw, field)
	if err != nil {
		return nil, err
	}
	if wireContent.Type != "input_text" && wireContent.Type != "output_text" {
		return nil, invalidField(field + ".type")
	}
	switch {
	case hasJSONValue(wireContent.PromptCacheBreakpoint):
		return nil, unsupportedField(field + ".prompt_cache_breakpoint")
	case hasJSONValue(wireContent.Annotations) && !isEmptyJSONArray(wireContent.Annotations):
		return nil, unsupportedField(field + ".annotations")
	case hasJSONValue(wireContent.Logprobs) && !isEmptyJSONArray(wireContent.Logprobs):
		return nil, unsupportedField(field + ".logprobs")
	}
	text := inference.SanitizeBodyText(wireContent.Text)
	if strings.TrimSpace(text) == "" {
		return nil, errBlankTextContent
	}
	content, contentErr := inference.NewTextContent(text)
	if contentErr != nil {
		return nil, invalidField(field + ".text")
	}
	return content, nil
}

// errBlankTextContent 标记纯空白文本块；由 decodeMessageContents 跳过而非整轮 400。
var errBlankTextContent = errors.New("blank text content block")

// decodeRefusalContent 解析历史 Assistant refusal 内容。
func decodeRefusalContent(raw json.RawMessage, field string) (inference.Content, error) {
	wireContent, err := decodeStrict[refusalContentDTO](raw, field)
	if err != nil {
		return nil, err
	}
	if wireContent.Type != "refusal" {
		return nil, invalidField(field + ".type")
	}
	content, contentErr := inference.NewRefusalContent(inference.SanitizeBodyText(wireContent.Refusal))
	if contentErr != nil {
		return nil, invalidField(field + ".refusal")
	}
	return content, nil
}

// decodeFunctionCall 解析完整且参数合法的历史函数调用。
func decodeFunctionCall(
	raw json.RawMessage,
	field string,
) (inference.Message, string, error) {
	wireCall, err := decodeStrict[functionCallDTO](raw, field)
	if err != nil {
		return inference.Message{}, "", err
	}
	if wireCall.Type != "function_call" ||
		(wireCall.Status != "" && wireCall.Status != "completed") {
		return inference.Message{}, "", invalidField(field)
	}
	var call inference.ToolCallContent
	var callErr error
	if wireCall.Namespace == "" {
		call, callErr = inference.NewToolCallContent(
			wireCall.CallID,
			wireCall.Name,
			[]byte(wireCall.Arguments),
		)
	} else {
		call, callErr = inference.NewNamespacedToolCallContent(
			wireCall.CallID,
			wireCall.Namespace,
			wireCall.Name,
			[]byte(wireCall.Arguments),
		)
	}
	if callErr != nil {
		return inference.Message{}, "", invalidField(field)
	}
	message, messageErr := inference.NewMessage(inference.RoleAssistant, call)
	if messageErr != nil {
		return inference.Message{}, "", invalidField(field)
	}
	return message, wireCall.CallID, nil
}

// decodeFunctionCallOutput 解析字符串或多模态函数结果。
func decodeFunctionCallOutput(
	raw json.RawMessage,
	field string,
) (inference.Message, string, error) {
	wireOutput, err := decodeStrict[functionCallOutputDTO](raw, field)
	if err != nil {
		return inference.Message{}, "", err
	}
	if wireOutput.Type != "function_call_output" ||
		(wireOutput.Status != "" && wireOutput.Status != "completed") {
		return inference.Message{}, "", invalidField(field)
	}
	contents, err := decodeMessageContents(wireOutput.Output, field+".output")
	if err != nil {
		return inference.Message{}, "", err
	}
	// Codex 的 goal_objective 等合成上下文项没有 call_id：它们不是真实工具
	// 调用的回执，按普通用户上下文消息保留，不参与 call_id 配对。
	if strings.TrimSpace(wireOutput.CallID) == "" {
		message, messageErr := inference.NewMessage(inference.RoleUser, contents...)
		if messageErr != nil {
			return inference.Message{}, "", invalidField(field)
		}
		return message, "", nil
	}
	result, resultErr := inference.NewToolResultContent(wireOutput.CallID, false, contents...)
	if resultErr != nil {
		return inference.Message{}, "", invalidField(field)
	}
	message, messageErr := inference.NewMessage(inference.RoleUser, result)
	if messageErr != nil {
		return inference.Message{}, "", invalidField(field)
	}
	return message, wireOutput.CallID, nil
}

// decodeReasoningItem 解析可见摘要和加密连续性历史项。
func decodeReasoningItem(raw json.RawMessage, field string) (inference.Message, error) {
	wireReasoning, err := decodeStrict[reasoningItemDTO](raw, field)
	if err != nil {
		return inference.Message{}, err
	}
	if wireReasoning.Type != "reasoning" {
		return inference.Message{}, invalidField(field)
	}
	// 历史 reasoning 只是可选的暖场上下文：未完成、空摘要或不可解密时跳过这一项，
	// 不能因此拒绝整个会话。
	if wireReasoning.Status != "" && wireReasoning.Status != "completed" {
		return inference.Message{}, errSkipInputItem
	}
	contents := make([]inference.Content, 0, len(wireReasoning.Summary)+1)
	for _, summary := range wireReasoning.Summary {
		if summary.Type != "summary_text" {
			continue
		}
		content, contentErr := inference.NewReasoningSummaryContent(inference.SanitizeBodyText(summary.Text))
		if contentErr != nil {
			continue
		}
		contents = append(contents, content)
	}
	if wireReasoning.EncryptedContent != "" {
		if content, contentErr := inference.NewEncryptedReasoningContent(wireReasoning.EncryptedContent); contentErr == nil {
			contents = append(contents, content)
		}
	}
	if len(contents) == 0 {
		return inference.Message{}, errSkipInputItem
	}
	if hasJSONValue(wireReasoning.Content) && !isEmptyJSONArray(wireReasoning.Content) {
		// 只有 content 没有 summary/encrypted 的项在上面已经因 contents 为空被跳过；
		// 其余情况丢弃未建模的 content，保留可用的摘要/密文。
	}
	message, messageErr := inference.NewMessage(inference.RoleAssistant, contents...)
	if messageErr != nil {
		return inference.Message{}, errSkipInputItem
	}
	return message, nil
}

// errSkipInputItem 表示该项是可选历史（reasoning/辅助项），跳过即可，不能 400。
var errSkipInputItem = errors.New("skip optional input item")

// inputItemError 在字段路径中补充输入项 type，便于从日志直接判断是哪种 item
// 携带了未知字段；type 经过诊断包的白名单清洗，不落正文。
func inputItemError(err error, field, itemType string) error {
	var decodeError *DecodeError
	if !errors.As(err, &decodeError) || !strings.HasPrefix(decodeError.field, field) {
		return err
	}
	suffix := strings.TrimPrefix(decodeError.field, field)
	context := decodediag.Discriminator("type", itemType)
	return &DecodeError{kind: decodeError.kind, field: field + "(" + context + ")" + suffix}
}
