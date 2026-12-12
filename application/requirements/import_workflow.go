package requirements

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// A project plan may target existing cards and refer to other tasks by key.
// The TodoList importer only creates new cards and understands concrete IDs.
// Never discard the plan's import policy or turn those links into root tasks.
func projectPlanField(key string) bool {
	for _, field := range []string{"importPolicy", "executionPolicy", "importOperation", "executionConstraint", "dependsOnKeys", "dependsOnIdsKnown", "unresolvedDependencyKeys"} {
		if strings.EqualFold(key, field) {
			return true
		}
	}
	return false
}

func hasExecutionConfig(item map[string]any) bool {
	for key, value := range item {
		if projectPlanField(key) || strings.EqualFold(key, "dependsOn") ||
			strings.EqualFold(key, "requirePublishedDependencies") || (strings.EqualFold(key, "workflow") && value != nil) {
			return true
		}
	}
	return false
}

// Vendor decoders use case-insensitive struct fields, while generic JSON uses
// exact map keys. Reject ambiguous spellings instead of dropping constraints.
func checkImportKeys(item map[string]any) error {
	for key := range item {
		if projectPlanField(key) {
			return fmt.Errorf("%w: 项目计划不能作为普通清单导入，请先核对导入策略、已有需求 ID、依赖和阶段账号", ErrInvalid)
		}
		for _, expected := range []string{"workflow", "requirePublishedDependencies", "dependsOn", "requirements", "items", "cards"} {
			if key != expected && strings.EqualFold(key, expected) {
				return fmt.Errorf("%w: 需求配置字段请使用 %s", ErrInvalid, expected)
			}
		}
	}
	return nil
}

func importContainerKey(key string) bool {
	return strings.EqualFold(key, "items") || strings.EqualFold(key, "requirements") || strings.EqualFold(key, "cards")
}

func isImportEnvelope(item map[string]any) bool {
	for key := range item {
		if importContainerKey(key) {
			return true
		}
	}
	return false
}

// Decode exactly one list. Never treat a misnamed envelope as a single
// runnable task just because the project also has a name or a title.
func genericImportRows(single map[string]any) ([]map[string]any, error) {
	if err := checkImportKeys(single); err != nil {
		return nil, err
	}
	if !isImportEnvelope(single) {
		return []map[string]any{single}, nil
	}
	if _, cards := single["cards"]; cards {
		return nil, fmt.Errorf("%w: cards 清单请使用 Trello 格式", ErrInvalid)
	}
	if hasExecutionConfig(single) {
		return nil, fmt.Errorf("%w: 阶段配置与前置依赖必须逐条设置", ErrInvalid)
	}
	entries, found := single["items"]
	if other, exists := single["requirements"]; exists {
		if found {
			return nil, fmt.Errorf("%w: 不能同时提供 items 与 requirements", ErrInvalid)
		}
		entries = other
	}
	rows, ok := entries.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: items 或 requirements 必须是需求数组", ErrInvalid)
	}
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		item, ok := row.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: 每条需求必须是 JSON 对象", ErrInvalid)
		}
		result = append(result, item)
	}
	return result, nil
}

// Inspect task keys, not arbitrary vendor text or labels named "workflow".
func containsExecutionConfig(content string) bool {
	var value any
	if err := json.Unmarshal([]byte(content), &value); err != nil {
		return true // a vendor decoder could still accept fields skipped here
	}
	rows, _ := value.([]any)
	if envelope, ok := value.(map[string]any); ok {
		if hasExecutionConfig(envelope) {
			return true
		}
		for key, values := range envelope {
			if importContainerKey(key) {
				entries, _ := values.([]any)
				rows = append(rows, entries...)
			}
		}
	}
	for _, row := range rows {
		item, _ := row.(map[string]any)
		if isImportEnvelope(item) || hasExecutionConfig(item) {
			return true
		}
	}
	return false
}

// Import only the three requested specs. Runs, review evidence, assignment
// and publication state must be earned again by the new requirement.
func importedWorkflow(value any) (*WorkflowConfig, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("%w: 无效的阶段配置", ErrInvalid)
	}
	var config WorkflowConfig
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("%w: 请核对 workflow 中的 Plan、Do 和 Review 配置", ErrInvalid)
	}
	if err := validateWorkflow(&config, WorkspaceKindLocal); err != nil {
		return nil, err
	}
	return &config, nil
}
