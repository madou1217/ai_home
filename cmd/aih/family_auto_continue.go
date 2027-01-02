package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/providerlaunch"
	codebuddyfamilystorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/codebuddyfamily"
	"github.com/madou1217/ai_home/internal/host/sessioninventory"
)

const (
	familyGoalResumeStartupWindow  = 60 * time.Second
	familyGoalResumeObserveWindow  = 6 * time.Second
	familyGoalResumePollInterval   = 250 * time.Millisecond
	familyGoalResumeRequestTimeout = 3 * time.Second
	familyGoalResumeMaxAttempts    = 3
)

// familyNativeResumeTarget 识别原生续接旗标（--resume <id> / --resume=<id> /
// --continue|-c）及其显式提示词。返回 hasResume=false 表示不是显式续接或发生
// 了 fork；hasPrompt=true 表示用户已经提供了自己的提示词，不应再自动恢复 goal。
func familyNativeResumeTarget(arguments []string) (sessionID string, hasResume bool, hasPrompt bool) {
	start := 0
	// Native Direct 账号位（数字别名）由 aih 消费，不是交给 CLI 的提示词。
	if len(arguments) > 0 && isNumericAccountToken(arguments[0]) {
		start = 1
	}
	for index := start; index < len(arguments); index++ {
		argument := arguments[index]
		trimmed := strings.TrimSpace(argument)
		if trimmed == "" {
			continue
		}
		if trimmed == "--" {
			// 逃生门之后全按原生参数继续解析；标准 -- 之后是位置提示词。
			continue
		}
		if !strings.HasPrefix(trimmed, "-") {
			hasPrompt = true
			continue
		}
		if trimmed == "--fork-session" {
			return "", false, hasPrompt
		}
		switch {
		case trimmed == "--resume" || trimmed == "-r":
			if index+1 < len(arguments) {
				next := strings.TrimSpace(arguments[index+1])
				if next != "" && !strings.HasPrefix(next, "-") {
					sessionID = next
					hasResume = true
					index++
				}
			}
		case strings.HasPrefix(trimmed, "--resume="):
			identity := strings.TrimSpace(strings.TrimPrefix(trimmed, "--resume="))
			if identity != "" && !strings.HasPrefix(identity, "-") {
				sessionID = identity
				hasResume = true
			}
		case trimmed == "--continue" || trimmed == "-c":
			hasResume = true
		case strings.Contains(trimmed, "="):
			// --flag=value 自带取值，不消耗下一个 token。
		case providerlaunch.ClaudeOptionRequiresValue(trimmed),
			trimmed == "--tool-mode",
			trimmed == "--context-window",
			trimmed == "--text-to-image-model",
			trimmed == "--image-to-image-model",
			trimmed == "--worktree-branch",
			trimmed == "--permission-mode-before-plan",
			trimmed == "--subagent-permission-mode":
			if index+1 < len(arguments) {
				index++
			}
		}
	}
	return sessionID, hasResume, hasPrompt
}

// startFamilyGoalAutoResume 在 CodeBuddy 家族通过原生 --resume/--continue 启动后，
// 用 CLI 自己的本地协议恢复被优雅退出暂停的 active goal：
//
//	GET  /api/v1/goal?sessionId=<id>
//	POST /api/v1/goal/resume {"sessionId":"<id>"}
//
// 不向会话追加任何用户消息。未暂停的 active goal 由官方 SessionStart(resume)
// hook 自行继续，这里不重复 kickoff；普通会话没有协议级重发接口，不伪造消息。
// 返回的函数会停止后台观察，进程退出前必须调用。
func startFamilyGoalAutoResume(
	ctx context.Context,
	providerID string,
	arguments []string,
	aiHomeDir string,
	hostHome string,
) func() {
	noop := func() {}
	if !codebuddyfamilystorage.IsFamilyProvider(providerID) {
		return noop
	}
	sessionID, hasResume, hasPrompt := familyNativeResumeTarget(arguments)
	if !hasResume || hasPrompt {
		return noop
	}
	// 必须在子进程启动前拍快照，作为读不到进程树时的兜底。
	beforePIDs := sessioninventory.HarnessProcessIDs(aiHomeDir, hostHome, providerID)
	watchCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runFamilyGoalAutoResume(watchCtx, providerID, sessionID, aiHomeDir, hostHome, beforePIDs)
	}()
	return func() {
		cancel()
		<-done
	}
}

type familyGoalState int

const (
	familyGoalUnknown familyGoalState = iota
	familyGoalInactive
	familyGoalUnpaused
	familyGoalPaused
)

func runFamilyGoalAutoResume(
	ctx context.Context,
	providerID string,
	targetSessionID string,
	aiHomeDir string,
	hostHome string,
	beforePIDs map[int]bool,
) {
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}

	startupTimer := time.NewTimer(familyGoalResumeStartupWindow)
	defer startupTimer.Stop()
	poll := time.NewTicker(familyGoalResumePollInterval)
	defer poll.Stop()

	var spawned sessioninventory.PaneHarnessProcess
	for spawned.EndpointURL == "" {
		if process, ok := sessioninventory.FindSpawnedHarnessProcess(
			ctx,
			aiHomeDir,
			hostHome,
			providerID,
			targetSessionID,
			beforePIDs,
		); ok {
			spawned = process
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-startupTimer.C:
			return
		case <-poll.C:
		}
	}
	baseURL := familyLoopbackBaseURL(spawned.EndpointURL)
	if baseURL == "" || strings.TrimSpace(spawned.SessionID) == "" {
		return
	}

	// 进程端点就绪时 goal restore 可能还在异步执行，给一个短观察窗口；
	// active 且未暂停由官方 hook 接管，active 且暂停由本地协议显式 resume。
	observeTimer := time.NewTimer(familyGoalResumeObserveWindow)
	defer observeTimer.Stop()
	attempts := 0
	for {
		switch familyGoalResumeState(ctx, client, baseURL, spawned.SessionID) {
		case familyGoalUnpaused:
			return
		case familyGoalPaused:
			attempts++
			if familyGoalResume(ctx, client, baseURL, spawned.SessionID) {
				return
			}
			if attempts >= familyGoalResumeMaxAttempts {
				return
			}
		case familyGoalInactive, familyGoalUnknown:
		}
		select {
		case <-ctx.Done():
			return
		case <-observeTimer.C:
			return
		case <-poll.C:
		}
	}
}

func familyLoopbackBaseURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(parsed.Scheme, "http") || parsed.Host == "" {
		return ""
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "127.0.0.1", "localhost", "::1":
		return parsed.Scheme + "://" + parsed.Host
	default:
		return ""
	}
}

func familyGoalResumeState(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	sessionID string,
) familyGoalState {
	requestCtx, cancel := context.WithTimeout(ctx, familyGoalResumeRequestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(
		requestCtx,
		http.MethodGet,
		baseURL+"/api/v1/goal?sessionId="+url.QueryEscape(sessionID),
		nil,
	)
	if err != nil {
		return familyGoalUnknown
	}
	request.Header.Set("x-codebuddy-request", "1")
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return familyGoalUnknown
	}
	defer func() { _ = response.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil || response.StatusCode != http.StatusOK {
		return familyGoalUnknown
	}
	var payload struct {
		Data *struct {
			Active *struct {
				Paused bool `json:"paused"`
			} `json:"active"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &payload) != nil || payload.Data == nil {
		return familyGoalUnknown
	}
	if payload.Data.Active == nil {
		return familyGoalInactive
	}
	if payload.Data.Active.Paused {
		return familyGoalPaused
	}
	return familyGoalUnpaused
}

func familyGoalResume(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	sessionID string,
) bool {
	body, err := json.Marshal(map[string]string{"sessionId": sessionID})
	if err != nil {
		return false
	}
	requestCtx, cancel := context.WithTimeout(ctx, familyGoalResumeRequestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(
		requestCtx,
		http.MethodPost,
		baseURL+"/api/v1/goal/resume",
		bytes.NewReader(body),
	)
	if err != nil {
		return false
	}
	request.Header.Set("x-codebuddy-request", "1")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	_ = response.Body.Close()
	return response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices
}
