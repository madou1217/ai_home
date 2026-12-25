package codeassist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"

	"github.com/madou1217/ai_home/core/accounts/agy"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/oauthutil"
	"github.com/madou1217/ai_home/internal/adapters/agy/clientversion"
)

const (
	clientSessionID = "00000000-0000-4000-8000-000000000000"
	maxProjectBytes = 2 * 1024 * 1024

	// antigravityClientBuild 是真实 agy CLI User-Agent 里的构建号。
	// 服务端不校验它的具体值，保留只为与 CLI 的请求形态一致。
	antigravityClientBuild = "1018951551"
)

// antigravityUserAgent 复刻 agy CLI 的客户端身份。
//
// 服务端按 User-Agent 区分客户端：`antigravity/<ver> darwin/arm64` 会被当成
// Code Assist 客户端，fetchAvailableModels 只返回 19~23 个模型且不含 gemini-4；
// 只有 `antigravity/cli/<ver> (aidev_client; ...)` 才返回 Antigravity 的完整
// 目录（Ultra 账号 29 个模型，含 gemini-4 argon/carbon 的 low/medium/high）。
func antigravityUserAgent() string {
	version := clientversion.Detect()
	if version == "" {
		// 没有观测到本机客户端版本：不下发 UA / x-client-version。
		return ""
	}
	return "antigravity/cli/" + version +
		" (aidev_client; os_type=" + antigravityOS(runtime.GOOS) +
		"; arch=" + antigravityArch(runtime.GOARCH) + "; cl=" + antigravityClientBuild +
		"; auth_method=consumer)"
}

// antigravityOS 把 Go 的 GOOS 映射成官方 UA 使用的 os_type。
//
// 官方 CLI 是 Electron 应用，取值随 Node 的 process.platform（darwin/win32/linux）。
// 不能写死 darwin：同一份网关代码在 Windows 上仍自称 macOS 客户端，本身就是一处
// 可区分的非官方指纹，而平台是运行主机的真实事实，不是需要观测的版本号。
func antigravityOS(goos string) string {
	if goos == "windows" {
		return "win32"
	}
	return goos
}

// antigravityArch 把 Go 的 GOARCH 映射成官方 UA 使用的 arch（amd64 -> x64）。
func antigravityArch(goarch string) string {
	if goarch == "amd64" {
		return "x64"
	}
	return goarch
}

// UserAgent 返回当前应自报的 Antigravity 客户端 UA；观测不到本机版本时为空。
//
// 供账号指纹展示与请求路径共用同一份身份，避免 WebUI 另写一份会漂移的格式串。
func UserAgent() string {
	return antigravityUserAgent()
}

// baseURL 返回进程级兜底或官方数据面根地址。
//
// 每次请求都重新读取，进程级配置在启动时写入，运行期不变但仍按值读取，
// 避免把兜底地址冻结在包初始化阶段。
func baseURL() string {
	return agy.EffectiveDefaultBaseURL()
}

// GenerateContentURL 返回 Code Assist 非流式 generateContent 的完整地址。
//
// 图片生成走这条入口：它与流式入口共享同一个 base，只是不带 `?alt=sse`。
// 导出它是为了让图片子系统复用同一份地址定义，而不是各写一份字面量。
func GenerateContentURL() string {
	return baseURL() + ":generateContent"
}

func loadProject(
	ctx context.Context,
	client HTTPClient,
	auth *agy.OAuthAuth,
) (string, error) {
	return loadProjectForToken(ctx, client, auth.AccessToken())
}

// loadProjectForToken 用裸 Access Token 查询账号的 Code Assist project（图片子系统只持有 token）。
func loadProjectForToken(
	ctx context.Context,
	client HTTPClient,
	accessToken string,
) (string, error) {
	payload, err := json.Marshal(map[string]any{
		"metadata": map[string]string{
			"ideType":    "ANTIGRAVITY",
			"platform":   "PLATFORM_UNSPECIFIED",
			"pluginType": "GEMINI",
		},
	})
	if err != nil {
		return "", ErrInvalidDependencies
	}
	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		baseURL()+":loadCodeAssist",
		strings.NewReader(string(payload)),
	)
	if err != nil {
		return "", ErrInvalidDependencies
	}
	applyTokenHeaders(request, accessToken, false)
	response, err := client.Do(request)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return "", err
	}
	if response == nil || response.Body == nil {
		return "", ErrInvalidDependencies
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK ||
		response.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64*1024))
		return "", fmt.Errorf("AGY Code Assist load project HTTP %d", response.StatusCode)
	}
	var document struct {
		Project string `json:"cloudaicompanionProject"`
	}
	if err := oauthutil.DecodeJSONResponse(
		response.Body,
		maxProjectBytes,
		&document,
	); err != nil || !validOpaque(document.Project) {
		return "", errors.New("AGY Code Assist project 响应无效")
	}
	return document.Project, nil
}

func applyHeaders(request *http.Request, auth *agy.OAuthAuth, claudeModel bool) {
	applyTokenHeaders(request, auth.AccessToken(), claudeModel)
}

func applyTokenHeaders(request *http.Request, accessToken string, claudeModel bool) {
	request.Header.Set("Authorization", "Bearer "+accessToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Accept-Encoding", "identity")
	// 版本只能来自真实观测：拿不到就不下发客户端身份头。
	if userAgent := antigravityUserAgent(); userAgent != "" {
		request.Header.Set("User-Agent", userAgent)
		request.Header.Set("x-client-name", "antigravity")
		request.Header.Set("x-client-version", clientversion.Detect())
	}
	request.Header.Set("x-vscode-sessionid", clientSessionID)
	if claudeModel {
		request.Header.Set("anthropic-beta", "claude-code-20250219")
	}
}

func validOpaque(value string) bool {
	return value != "" && value == strings.TrimSpace(value) &&
		len(value) <= 1024 && !strings.ContainsAny(value, "\r\n\x00")
}
