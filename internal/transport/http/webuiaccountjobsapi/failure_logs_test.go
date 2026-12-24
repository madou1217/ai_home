package webuiaccountjobsapi_test

import (
	"strings"
	"testing"
	"time"

	accountauth "github.com/madou1217/ai_home/application/accountauth"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountjobsapi"
)

func TestSerializeJobFailedJobExposesTerminalLogs(t *testing.T) {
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
	job := webuiaccountjobsapi.SerializeJob(failed)
	if job["status"] != "failed" || job["error"] != "account_conflict" || job["failureCode"] != "account_conflict" {
		t.Fatalf("status/error fields = %#v", job)
	}
	logs, _ := job["logs"].(string)
	const want = "该账号身份已被占用或仍带有删除标记，无法写入账号库。"
	if !strings.Contains(logs, "授权失败：") || !strings.Contains(logs, want) {
		t.Fatalf("logs = %q, want terminal failure explanation containing %q", logs, want)
	}
}
