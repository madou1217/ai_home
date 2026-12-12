package requirements

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

func hasExecutionConfig(item map[string]any) bool {
	for key, value := range item {
		if strings.EqualFold(key, "requirePublishedDependencies") || (strings.EqualFold(key, "workflow") && value != nil) {
			return true
		}
	}
	return false
}

// Vendor decoders use case-insensitive struct fields, while generic JSON uses
// exact map keys. Reject ambiguous spellings instead of dropping constraints.
func checkImportKeys(item map[string]any) error {
	for key := range item {
		for _, expected := range []string{"workflow", "requirePublishedDependencies", "dependsOn"} {
			if key != expected && strings.EqualFold(key, expected) {
				return fmt.Errorf("%w: 需求配置字段请使用 %s", ErrInvalid, expected)
			}
		}
	}
	return nil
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
			if strings.EqualFold(key, "items") || strings.EqualFold(key, "requirements") || strings.EqualFold(key, "cards") {
				entries, _ := values.([]any)
				rows = append(rows, entries...)
			}
		}
	}
	for _, row := range rows {
		item, _ := row.(map[string]any)
		if hasExecutionConfig(item) {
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
