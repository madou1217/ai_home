package main

import (
	"net/url"
	"strconv"
)

// frontDoorBaseURL 只反映旧启动参数，不再向 HTTP 路由提供回退目标。
func (config commandConfig) frontDoorBaseURL() string {
	if !config.frontDoor {
		return ""
	}
	return config.nodeBaseURL
}

// loopbackURLPort 在 isLoopbackBaseURL 之后检查旧参数要求的裸地址和显式端口。
// 路径前缀以前由反向代理构造器拒绝；保留该约束，但不再创建代理。
func loopbackURLPort(baseURL string) (int, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Path != "" && parsed.Path != "/") {
		return 0, errInvalidCommandConfig
	}
	raw := parsed.Port()
	if raw == "" {
		return 0, errInvalidCommandConfig
	}
	port, convErr := strconv.Atoi(raw)
	if convErr != nil || port < 1 || port > 65535 {
		return 0, errInvalidCommandConfig
	}
	return port, nil
}
