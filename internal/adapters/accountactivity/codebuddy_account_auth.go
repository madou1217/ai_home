package accountactivity

import (
	"github.com/madou1217/ai_home/internal/adapters/codebuddyfamily/cliversion"
	"strings"
)

// Shared host authentication headers, independent of any activity business protocol.
func buildCodebuddyAccountHeaders(credential *CodebuddySharedCredential, record AccountRecord) map[string]string {
	headers := map[string]string{
		"Accept":        "application/json",
		"Authorization": "Bearer " + strings.TrimSpace(credential.AccessToken),
		"Content-Type":  "application/json",
		"X-User-Id":     strings.TrimSpace(credential.UID),
	}
	// 只用真实观测到的官方 UA：拿不到就不发，绝不带 aih 自有标识去敲官方端点。
	if userAgent := cliversion.UserAgent(cliversion.Current()); userAgent != "" {
		headers["User-Agent"] = userAgent
	}
	if dom := strings.TrimSpace(credential.Domain); dom != "" {
		headers["X-Domain"] = dom
	}
	entID := strings.TrimSpace(credential.EnterpriseID)
	if entID == "" {
		if credMap := unwrapCodebuddyCredMap(record.NativeAuth); credMap != nil {
			if acct, ok := credMap["account"].(map[string]any); ok && acct != nil {
				entID = firstMapText(acct, "enterpriseId", "enterprise_id")
			}
		}
	}
	if entID != "" {
		headers["X-Enterprise-Id"] = entID
		headers["X-Tenant-Id"] = entID
	}
	return headers
}
