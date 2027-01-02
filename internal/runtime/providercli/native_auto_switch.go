package providercli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/providerlaunch"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/runtime/providersessionhook"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
)

// nativeAutoSwitchProxy abstracts provider-specific transparent loopback proxies
// used to switch accounts in-session without restarting the foreground CLI.
type nativeAutoSwitchProxy interface {
	http.Handler
	envVarName() string
	startSwitchEvents(ctx context.Context, environment []string) func()
	close()
}

// autoSwitchEnvCustomizer lets a proxy inject baseURL via merged provider config
// JSON (OpenCode) instead of a single environment variable.
type autoSwitchEnvCustomizer interface {
	withProxyEnvironment(environment []string, proxyURL string) ([]string, map[string]string, []string)
}

type autoSwitchUsageConfig struct {
	Enabled               bool
	RemainingThresholdBPS int
}

// autoSwitchPersistWait 把冷却剩余时间规整为运行态契约要求的整毫秒。
//
// 上游 resetAt 通常只有毫秒精度，而 time.Now() 带纳秒；直接相减得到的 Duration
// 会被 runtimecore.NewFailure 以 retryAfter%time.Millisecond != 0 拒绝，导致冷却
// 只留在内存、无法持久化到账号列表。按毫秒差计算既不丢恢复时刻，也保证写库成功。
func autoSwitchPersistWait(now, until time.Time) time.Duration {
	waitMS := until.UnixMilli() - now.UnixMilli()
	if waitMS <= 0 {
		waitMS = 1
	}
	if limitMS := runtimecore.MaxCooldownHint.Milliseconds(); waitMS > limitMS {
		// 领域只允许 24h 的 cooldown 提示；真实的更长恢复时刻仍由调用方留在内存等待。
		waitMS = limitMS
	}
	return time.Duration(waitMS) * time.Millisecond
}

// newNativeAutoSwitch creates the appropriate transparent loopback proxy for
// supported OAuth native-direct providers when auto_switch is enabled.
func (runner *Runner) newNativeAutoSwitch(
	ctx context.Context,
	spec providerlaunch.LaunchSpec,
	environment []string,
) (nativeAutoSwitchProxy, error) {
	if runner == nil || runner.autoSwitchStore == nil || strings.TrimSpace(runner.aiHomeDir) == "" {
		return nil, nil
	}
	if spec.Runtime().Kind() != providerlaunch.RuntimeKindDirectProcess ||
		!strings.EqualFold(strings.TrimSpace(spec.Credential().Kind()), "oauth") {
		return nil, nil
	}
	providerID := strings.ToLower(strings.TrimSpace(spec.ProviderID()))
	if opencodeAutoSwitchProvider(providerID) {
		return newOpenCodeAutoSwitch(ctx, runner, spec)
	}
	if spec.Projection().Mode() != providerlaunch.ProjectionModeFakeHome {
		return nil, nil
	}
	switch {
	case codebuddyAutoSwitchProvider(providerID):
		proxy, err := runner.newCodeBuddyAutoSwitch(ctx, spec)
		if err != nil || proxy == nil {
			return nil, err
		}
		return proxy, nil
	case agyAutoSwitchProvider(providerID):
		proxy, err := runner.newAgyAutoSwitch(ctx, spec, environment)
		if err != nil || proxy == nil {
			return nil, err
		}
		return proxy, nil
	default:
		return nil, nil
	}
}

// readAutoSwitchUsageConfig reads global config:usage auto-switch settings.
// Failures fall back to disabled so config read issues never block CLI launch.
func readAutoSwitchUsageConfig(ctx context.Context, aiHomeDir string) autoSwitchUsageConfig {
	databasePath, err := appstate.DatabasePath(aiHomeDir)
	if err != nil {
		return autoSwitchUsageConfig{}
	}
	raw, found, err := appstate.ReadKV(ctx, databasePath, appstate.KeyUsageConfig)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return autoSwitchUsageConfig{}
	}
	var config struct {
		AutoSwitch             bool `json:"auto_switch"`
		ThresholdPct           *int `json:"threshold_pct"`
		AutoSwitchRemainingPct *int `json:"auto_switch_remaining_pct"`
	}
	if json.Unmarshal([]byte(raw), &config) != nil {
		return autoSwitchUsageConfig{}
	}
	remainingPct := 0
	if config.AutoSwitchRemainingPct != nil {
		remainingPct = *config.AutoSwitchRemainingPct
	} else if config.ThresholdPct != nil {
		remainingPct = 100 - *config.ThresholdPct
	}
	if remainingPct < 0 {
		remainingPct = 0
	} else if remainingPct > 100 {
		remainingPct = 100
	}
	return autoSwitchUsageConfig{
		Enabled:               config.AutoSwitch,
		RemainingThresholdBPS: remainingPct * 100,
	}
}

func autoSwitchLogPathFor(aiHomeDir string, filename string) string {
	directory := filepath.Join(aiHomeDir, "logs")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return ""
	}
	return filepath.Join(directory, filename)
}

// startAutoSwitchEventsWorker runs one bounded, joined worker per launch.
// Title transport failures must never delay a healthy-account replay or print
// over the foreground TUI.
func startAutoSwitchEventsWorker(
	ctx context.Context,
	aiHomeDir string,
	providerID string,
	environment []string,
	onLog func(string),
) (func(sessionevents.AccountSwitch), func()) {
	token, _ := environmentValue(environment, providersessionhook.LaunchTokenEnv)
	workerCtx, cancel := context.WithCancel(ctx)
	events := make(chan sessionevents.AccountSwitch, 16)
	done := make(chan struct{})
	emit := func(event sessionevents.AccountSwitch) {
		if sessionevents.ObserveAccountSwitch(ctx, event) || strings.TrimSpace(token) == "" {
			return
		}
		select {
		case events <- event:
		default:
			if onLog != nil {
				onLog("标题换号事件队列已满，跳过提示")
			}
		}
	}
	go func() {
		defer close(done)
		for {
			select {
			case <-workerCtx.Done():
				return
			case event := <-events:
				deliveryCtx, stop := context.WithTimeout(workerCtx, 2*time.Second)
				var err error
				for attempt := 0; attempt < 3; attempt++ {
					err = providersessionhook.SendAccountSwitch(deliveryCtx, aiHomeDir, providerID, token, event)
					if err == nil || deliveryCtx.Err() != nil {
						break
					}
					timer := time.NewTimer(150 * time.Millisecond)
					select {
					case <-deliveryCtx.Done():
					case <-timer.C:
					}
					timer.Stop()
				}
				stop()
				if err != nil && workerCtx.Err() == nil && onLog != nil {
					onLog("标题换号事件发送失败；不影响推理")
				}
			}
		}
	}()
	return emit, func() { cancel(); <-done }
}

// runNativeDirectProcess 在需要自动换号时启动本地透明代理，并注入对应上游环境变量
// 与环回 NO_PROXY 绕过；代理生命周期与前台 CLI 完全一致。
func (runner *Runner) runNativeDirectProcess(
	ctx context.Context,
	providerID string,
	path string,
	arguments []string,
	environment []string,
	proxy nativeAutoSwitchProxy,
) error {
	if proxy == nil {
		return runner.runPreparedProviderProcess(ctx, providerID, path, arguments, environment)
	}
	defer proxy.close()
	stopSwitchEvents := proxy.startSwitchEvents(ctx, environment)
	defer stopSwitchEvents()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		// 自动换号是增强能力，代理起不来时仍按原样启动 CLI。
		_, _ = fmt.Fprintf(runner.stderr, "[aih] 自动换号代理启动失败，按原样启动: %v\n", err)
		return runner.runPreparedProviderProcess(ctx, providerID, path, arguments, environment)
	}
	var httpHandler http.Handler = proxy
	if switcher, ok := proxy.(manualAccountSwitchProxy); ok {
		launchToken, _ := environmentValue(environment, providersessionhook.LaunchTokenEnv)
		controlHandler, cleanupControl, ctrlErr := setupManualSwitchControl(switcher, listener.Addr().String(), launchToken)
		if ctrlErr == nil {
			httpHandler = controlHandler
			defer cleanupControl()
		}
	}
	server := &http.Server{Handler: httpHandler, ReadHeaderTimeout: 10 * time.Second}
	serverDone := make(chan error, 1)
	go func() {
		serveErr := server.Serve(listener)
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
		serverDone <- serveErr
		close(serverDone)
	}()

	proxyURL := "http://" + listener.Addr().String()
	extraToSet := map[string]string{}
	var extraToUnset []string
	if customizer, ok := proxy.(autoSwitchEnvCustomizer); ok {
		var customExtra map[string]string
		var customUnset []string
		baseForCustom := append([]string(nil), environment...)
		for k, v := range runner.extraEnv {
			baseForCustom = setEnvironmentValue(baseForCustom, k, v)
		}
		for _, u := range runner.extraUnsetEnv {
			baseForCustom = removeEnvironmentName(baseForCustom, u)
		}
		environment, customExtra, customUnset = customizer.withProxyEnvironment(baseForCustom, proxyURL)
		for k, v := range customExtra {
			extraToSet[k] = v
		}
		extraToUnset = append(extraToUnset, customUnset...)
	} else {
		envVar := proxy.envVarName()
		extraToSet[envVar] = proxyURL
		extraToUnset = append(extraToUnset, envVar)
	}
	for _, u := range extraToUnset {
		environment = removeEnvironmentName(environment, u)
	}
	for k, v := range extraToSet {
		environment = setEnvironmentValue(environment, k, v)
	}
	environment = ensureLoopbackProxyBypass(environment)
	// runProviderProcess 会再次应用 extraEnv/extraUnsetEnv：把代理地址与环回
	// NO_PROXY 放进 extraEnv 并确保不被出口清理掉，避免投影/出口环境最后覆盖它。
	clone := *runner
	clone.extraEnv = make(map[string]string, len(runner.extraEnv)+len(extraToSet)+3)
	for name, value := range runner.extraEnv {
		clone.extraEnv[name] = value
	}
	for k, v := range extraToSet {
		clone.extraEnv[k] = v
	}
	clone.extraUnsetEnv = append([]string(nil), runner.extraUnsetEnv...)
	for _, u := range extraToUnset {
		clone.extraUnsetEnv = removeEnvironmentName(clone.extraUnsetEnv, u)
	}
	for _, bypassName := range []string{"NO_PROXY", "no_proxy"} {
		if value, ok := environmentValue(environment, bypassName); ok {
			clone.extraEnv[bypassName] = value
		}
		clone.extraUnsetEnv = removeEnvironmentName(clone.extraUnsetEnv, bypassName)
	}

	processCtx, cancelProcess := context.WithCancel(ctx)
	defer cancelProcess()
	processDone := make(chan error, 1)
	go func() {
		processDone <- clone.runPreparedProviderProcess(
			processCtx,
			providerID,
			path,
			arguments,
			environment,
		)
	}()
	select {
	case err := <-processDone:
		shutdownHTTPServer(server)
		<-serverDone
		return err
	case err := <-serverDone:
		cancelProcess()
		<-processDone
		if err == nil {
			return fmt.Errorf("%s 自动换号代理异常退出", providerID)
		}
		return err
	case <-ctx.Done():
		cancelProcess()
		shutdownHTTPServer(server)
		<-serverDone
		<-processDone
		return ctx.Err()
	}
}

func removeEnvironmentName(environment []string, name string) []string {
	normalized := strings.ToUpper(strings.TrimSpace(name))
	result := make([]string, 0, len(environment))
	for _, entry := range environment {
		entryName, _, found := strings.Cut(entry, "=")
		if found {
			if strings.ToUpper(strings.TrimSpace(entryName)) == normalized {
				continue
			}
		} else if strings.ToUpper(strings.TrimSpace(entry)) == normalized {
			continue
		}
		result = append(result, entry)
	}
	return result
}
