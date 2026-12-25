package webuiaccountsapi

import (
	"encoding/json"
	"strings"
)

// credentialClientProfileForDisplay 从静态凭据事实还原账号页的客户端 personal
// provider 配置。凭据 JSON 是唯一真值：UI 镜像不保存模型/协议，旧账号与 OAuth
// 账号自然得到空值，编辑弹窗据此显示空列表（提交空值 = 使用合同默认）。
func credentialClientProfileForDisplay(fact accountFact) ([]string, string) {
	protocol := strings.TrimSpace(fact.CredentialProtocol)
	raw := strings.TrimSpace(fact.CredentialModelIDsJSON)
	if raw == "" || raw == "[]" {
		return nil, protocol
	}
	var modelIDs []string
	if err := json.Unmarshal([]byte(raw), &modelIDs); err != nil {
		return nil, protocol
	}
	cleaned := make([]string, 0, len(modelIDs))
	for _, modelID := range modelIDs {
		if trimmed := strings.TrimSpace(modelID); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	return cleaned, protocol
}
