package acpclient

import (
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func TestValidateModelSelectionDoesNotMigrateResumedSession(t *testing.T) {
	models := acp.SessionConfigSelectOptionsUngrouped{
		{Name: "Model A", Value: "model-a"},
		{Name: "Model B", Value: "model-b"},
	}
	efforts := acp.SessionConfigSelectOptionsUngrouped{
		{Name: "Medium", Value: "medium"},
		{Name: "High", Value: "high"},
	}
	options := []acp.SessionConfigOption{
		{Select: &acp.SessionConfigOptionSelect{Id: "model", CurrentValue: "model-a", Options: acp.SessionConfigSelectOptions{Ungrouped: &models}}},
		{Select: &acp.SessionConfigOptionSelect{Id: "reasoning_effort", CurrentValue: "medium", Options: acp.SessionConfigSelectOptions{Ungrouped: &efforts}}},
	}
	if err := validateModelSelectionWithIDs(options, "model-a", "medium", "model", "reasoning_effort"); err != nil {
		t.Fatalf("matching persisted selection: %v", err)
	}
	if err := validateModelSelectionWithIDs(options, "model-b", "medium", "model", "reasoning_effort"); err == nil {
		t.Fatal("model migration was accepted")
	}
	if err := validateModelSelectionWithIDs(options, "model-a", "high", "model", "reasoning_effort"); err == nil {
		t.Fatal("effort migration was accepted")
	}
}
