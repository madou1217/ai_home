package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/accounts/managementapi"
	"github.com/madou1217/ai_home/internal/runtime/harnessrun"
)

func modelsServerBrowserView(runtime commandRuntime, invocation modelsInvocation) serverBrowserView {
	scope := invocation.scope.Provider
	if scope == "" {
		scope = "全部 Provider"
	}
	if invocation.scope.Harness != "" {
		scope = invocation.scope.Harness + " / " + scope
	}
	if invocation.scope.Account != "" {
		scope += " · " + invocation.scope.Account
	}
	return serverBrowserView{
		commandKeys: true, scope: scope, content: "模型", localEndpoint: "当前管理连接 · 缓存目录", example: "aih codex models --server <name|id>",
		open: func(ctx context.Context, entry serverBrowserEntry, terminal *terminalSession) error {
			next := invocation
			next.server, next.selectServer = entry.id, false
			return runModelsView(ctx, runtime, next, terminal)
		},
	}
}

func modelsReadConnection(ctx context.Context, runtime commandRuntime, requested string) (managementapi.Config, *serverReadOrigin, error) {
	if requested != "" {
		home, err := resolveAIHomeDir(runtime)
		if err != nil {
			return managementapi.Config{}, nil, err
		}
		connection, err := resolveSavedServerRead(ctx, runtime, home, requested)
		if err != nil {
			return managementapi.Config{}, nil, err
		}
		return connection.config, connection.origin, nil
	}
	key := lookupOrDefault(runtime.lookupEnv, "AIH_SERVER_MANAGEMENT_KEY", "")
	if key == "" {
		return managementapi.Config{}, nil, fmt.Errorf("models 需要 AIH_SERVER_MANAGEMENT_KEY")
	}
	return managementapi.Config{BaseURL: resolveManagementBaseURL(runtime), ManagementKey: key}, nil, nil
}

// Only individual reads are time-bounded. Browsing time is never an API timeout.
func runModelsView(ctx context.Context, runtime commandRuntime, invocation modelsInvocation, terminal *terminalSession) error {
	config, origin, err := modelsReadConnection(ctx, runtime, invocation.server)
	if err != nil {
		return err
	}
	load := func(ctx context.Context) (harnessrun.ModelsList, error) {
		readCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		result, err := harnessrun.ListModels(readCtx, runtime.managementAPI, config, invocation.scope)
		if err != nil {
			if origin != nil {
				return result, fmt.Errorf("读取 Server %s 的模型目录失败（不会回退本机）: %w", origin.Name, err)
			}
			return result, fmt.Errorf("读取 Server 模型目录失败: %w", err)
		}
		return result, nil
	}
	back := terminal != nil
	interactive := !invocation.json && terminalInteractive(runtime.stdin, runtime.stdout) && lookupOrDefault(runtime.lookupEnv, "AIH_PAGER", "") != "0"
	if interactive && terminal == nil {
		terminal, err = openTerminalSessionInput(runtime, pickerInputOptions{includePaste: true, commandKeys: true})
		if err != nil {
			return err
		}
		if terminal != nil {
			defer terminal.close()
		}
	}
	var result harnessrun.ModelsList
	if terminal != nil {
		label := "当前管理连接 · 只读缓存"
		if origin != nil {
			label = origin.Name + " · 只读缓存"
		}
		var loaded bool
		result, loaded, err = loadTerminalRead(ctx, runtime, terminal, "模型目录", label, "正在读取模型目录…", back, load)
		if err != nil || !loaded {
			return err
		}
	} else {
		result, err = load(ctx)
		if err != nil {
			return err
		}
	}
	if invocation.json {
		encoder := json.NewEncoder(runtime.stdout)
		encoder.SetEscapeHTML(false)
		// Existing source remains the API path; optional server is public provenance.
		return encoder.Encode(struct {
			harnessrun.ModelsList
			Server *serverReadOrigin `json:"server,omitempty"`
		}{ModelsList: result, Server: origin})
	}
	hud, ok := buildModelsHUD(runtime, result, origin)
	if !ok {
		if origin != nil {
			_, _ = fmt.Fprintln(runtime.stdout, "Server · "+origin.Name+" · "+origin.ProfileID+" · 只读")
		}
		writeModelsList(runtime.stdout, result)
		return nil
	}
	render := func(width int) string {
		old := hud.width
		hud.width = width
		text := hud.Render()
		hud.width = old
		return text
	}
	if terminal == nil {
		width, _ := terminalSize(runtime.stdout)
		_, err = io.WriteString(runtime.stdout, render(width))
		return err
	}
	width, height := terminalSize(runtime.stdout)
	if !back && lookupOrDefault(runtime.lookupEnv, "AIH_PAGER", "") != "1" && len(reportLines(render(width))) <= height {
		terminal.close()
		_, err = io.WriteString(runtime.stdout, render(width))
		return err
	}
	err = runModelsBrowser(ctx, runtime, terminal, result, origin, back)
	if back {
		return err
	}
	if jumpReq, jumped := ofExtractNavJump(err); jumped {
		ofPrepareNavTransition(runtime.stdout, jumpReq)
		terminal.close()
		clearTerminalActivityLine()
		return runOFNavLoop(ctx, runtime, jumpReq)
	}
	terminal.close()
	clearTerminalActivityLine()
	if lookupOrDefault(runtime.lookupEnv, "AIH_KEEP_REPORT", "") == "1" {
		width, _ = terminalSize(runtime.stdout)
		if _, writeErr := io.WriteString(runtime.stdout, render(width)); writeErr != nil {
			return writeErr
		}
	}
	if errors.Is(err, errTerminalInputClosed) {
		return nil
	}
	return err
}
