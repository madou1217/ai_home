package webuiaccountliveapi

// 实时账号视图里的国内站共享账号折叠。
//
// codebuddycn 与 workbuddycn 是国内同一真实账号的两个客户端入口（同一 uid /
// 同一腾讯 Copilot realm）。账号库必须按 Provider 保留各自的投影行（启动、
// 模型目录、凭据回写都以 Provider 为边界），但账号页只应看到一张卡片：
// 实时视图在这里把同一 SharedAccountKey 的多行折成一行，其他绑定降级为
// ClientBindings 入口。管理列表（CLI 选号/启动）保持逐行，不受影响。

import (
	"strings"

	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountsapi"
)

func foldSharedAccountRows(rows []webuiaccountsapi.Row) []webuiaccountsapi.Row {
	if len(rows) < 2 {
		return rows
	}
	groups := map[string][]int{}
	for index := range rows {
		key := strings.TrimSpace(rows[index].SharedAccountKey)
		if key == "" {
			continue
		}
		groups[key] = append(groups[key], index)
	}
	omit := make([]bool, len(rows))
	omitted := 0
	for _, indexes := range groups {
		if len(indexes) < 2 {
			continue
		}
		canonical := indexes[0]
		for _, index := range indexes {
			// CLI 能力最完整的国内站成员作为卡片主身份；桌面端条目作为绑定入口。
			if rows[index].Provider == "codebuddycn" {
				canonical = index
				break
			}
		}
		bindings := make([]webuiaccountsapi.ClientBinding, 0, len(indexes)-1)
		for _, index := range indexes {
			if index == canonical {
				continue
			}
			omit[index] = true
			omitted++
			bindings = append(bindings, webuiaccountsapi.ClientBinding{
				Provider:    rows[index].Provider,
				AccountRef:  rows[index].AccountRef,
				DisplayID:   rows[index].DisplayID,
				DisplayName: rows[index].DisplayName,
			})
		}
		rows[canonical].ClientBindings = bindings
	}
	if omitted == 0 {
		return rows
	}
	folded := make([]webuiaccountsapi.Row, 0, len(rows)-omitted)
	for index := range rows {
		if omit[index] {
			continue
		}
		folded = append(folded, rows[index])
	}
	return folded
}
