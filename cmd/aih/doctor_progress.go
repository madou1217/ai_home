package main

import (
	"fmt"

	"github.com/madou1217/ai_home/internal/runtime/doctor"
)

func doctorProgressObserver(runtime commandRuntime, asJSON bool) func(doctor.Progress) {
	if asJSON || runtime.activity == nil {
		return nil
	}
	return func(progress doctor.Progress) {
		label := doctorProgressLabel(progress.ID)
		if label == "" {
			label = progress.Name
		}
		prefix := fmt.Sprintf("[%d/%d] %s", progress.Index, progress.Total, label)
		if progress.Result == nil {
			runtime.activity.stage(prefix)
			return
		}
		result := progress.Result
		state := "通过"
		switch result.Status {
		case doctor.StatusWarn:
			state = "需留意"
		case doctor.StatusFail:
			state = "失败"
		}
		runtime.activity.result(prefix+" · "+state+" · "+result.Summary, result.Status != doctor.StatusPass)
	}
}

func doctorProgressLabel(id string) string {
	switch id {
	case "host.runtime":
		return "宿主与运行时"
	case "host.fd_limit":
		return "文件句柄限制"
	case "host.disk_space":
		return "磁盘可用空间"
	case "server.reachability":
		return "本地 Server 连通性"
	case "server.autostart":
		return "驻留服务状态"
	case "network.identity_db":
		return "网络身份数据库"
	case "network.certificates":
		return "剪贴板证书"
	case "network.outbound_interface":
		return "出口网络接口"
	case "workspace.fuse_sandbox":
		return "工作区与沙箱"
	case "plugins.trust_policy":
		return "插件信任策略"
	case "storage.aih_db":
		return "数据库完整性（大库可能较慢）"
	case "storage.backup_freshness":
		return "备份新鲜度"
	default:
		return ""
	}
}
