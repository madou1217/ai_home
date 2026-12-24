package webuiaccountaddapi_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	accountauth "github.com/madou1217/ai_home/application/accountauth"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountaddapi"
)

func jobViewJSON(t *testing.T, job accountauth.Job) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(webuiaccountaddapi.NewJobView(job))
	if err != nil {
		t.Fatalf("marshal job view error = %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal job view error = %v", err)
	}
	return decoded
}

func TestNewJobViewFailedJobExposesFailureMessageAndLogs(t *testing.T) {
	createdAt := time.UnixMilli(1_798_108_800_000).UTC()
	finishedAt := createdAt.Add(20 * time.Second)
	failed := accountauth.RestoreJob(accountauth.JobRecord{
		ID:         "job_zcode_failed",
		ProviderID: "zcode",
		Purpose:    accountauth.PurposeRegister,
		Status:     accountauth.StatusFailed,
		CreatedAt:  createdAt,
		ExpiresAt:  createdAt.Add(5 * time.Minute),
		UpdatedAt:  finishedAt,
		FinishedAt: finishedAt,
		ErrorCode:  "account_conflict",
	})
	view := jobViewJSON(t, failed)
	if view["status"] != "failed" || view["failureCode"] != "account_conflict" {
		t.Fatalf("status/failureCode = %#v/%#v, want failed/account_conflict", view["status"], view["failureCode"])
	}
	const wantMessage = "该账号身份已被占用或仍带有删除标记，无法写入账号库。"
	errorText, _ := view["error"].(string)
	if strings.TrimSpace(errorText) == "" || errorText != wantMessage {
		t.Fatalf("error = %q, want %q", errorText, wantMessage)
	}
	logs, _ := view["logs"].(string)
	if !strings.Contains(logs, "授权失败：") || !strings.Contains(logs, wantMessage) {
		t.Fatalf("logs = %q, want terminal failure explanation", logs)
	}
}

func TestNewJobViewRunningJobKeepsWaitingLogsAndEmptyError(t *testing.T) {
	createdAt := time.UnixMilli(1_798_108_800_000).UTC()
	running := accountauth.RestoreJob(accountauth.JobRecord{
		ID:         "job_zcode_running",
		ProviderID: "zcode",
		Purpose:    accountauth.PurposeRegister,
		Status:     accountauth.StatusPending,
		CreatedAt:  createdAt,
		ExpiresAt:  createdAt.Add(5 * time.Minute),
		UpdatedAt:  createdAt,
	})
	view := jobViewJSON(t, running)
	if view["status"] != "running" {
		t.Fatalf("status = %#v, want running", view["status"])
	}
	if errorText, _ := view["error"].(string); errorText != "" {
		t.Fatalf("error = %q, want empty for running job", errorText)
	}
	if logs, _ := view["logs"].(string); strings.TrimSpace(logs) == "" {
		t.Fatal("running job logs must not be empty")
	}
}
