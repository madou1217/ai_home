package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/application/pluginruntime"
)

// The Go inventory reports projected capabilities, not host liveness. Older
// servers may instead supply an explicit runtime state in the list response.
func pluginInventorySummary(result map[string]any) string {
	runtime, _ := result["runtime"].(map[string]any)
	parts := []string{"revision " + numberText(result["revision"])}
	if state := stringValue(runtime["state"]); state != "" {
		parts = append(parts, "运行时 "+state)
	} else if instances, ok := runtime["instances"].([]any); ok {
		var projected, retiring int
		for _, item := range instances {
			instance, _ := item.(map[string]any)
			switch stringValue(instance["status"]) {
			case pluginruntime.InstanceStatusProjected:
				projected++
			case pluginruntime.InstanceStatusRetiring:
				retiring++
			}
		}
		parts = append(parts, fmt.Sprintf("已投影插件实例 %d · 排空中 %d", projected, retiring))
	}
	if generation := numberText(runtime["activeGeneration"]); generation != "" {
		parts = append(parts, "代次 "+generation)
	}
	return strings.Join(parts, " · ")
}

// hostPid may refer to the shared JS host or to one process plugin. It is
// neither the gateway PID nor a count of the server's child processes.
func pluginHostSummary(result map[string]any) string {
	runtime, _ := result["runtime"].(map[string]any)
	var parts []string
	if state := stringValue(runtime["state"]); state != "" {
		parts = append(parts, "插件运行时 "+state)
	}
	if desired := numberText(runtime["desiredPlugins"]); desired != "" {
		parts = append(parts, "目标实例 "+desired)
	}
	if pid, err := strconv.Atoi(numberText(runtime["hostPid"])); err == nil && pid > 0 {
		parts = append(parts, fmt.Sprintf("插件宿主 PID %d（非网关）", pid))
	}
	return strings.Join(parts, " · ")
}
