package systemproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Takeover is a single scoped CLI operation. Its baseline is captured before
// planning. The backend compares it again while planning the actual writes.
type Takeover struct {
	before  Snapshot
	options ApplyOptions
	owned   ServiceState
}

// Only macOS has multiple independent services. Do not make an unrelated
// adapter's state a prerequisite for checking or restoring the chosen one.
type serviceReader interface {
	captureService(context.Context, runner, string) (Snapshot, error)
}

func captureTarget(ctx context.Context, name string) (Snapshot, error) {
	if reader, ok := currentBackend().(serviceReader); ok {
		return reader.captureService(nonNilContext(ctx), commandRunner{}, name)
	}
	snapshot, err := Capture(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if len(snapshot.Services) != 1 || name != "" && name != snapshot.Services[0].Service {
		return Snapshot{}, ErrServiceNotFound
	}
	return snapshot, nil
}

// PrepareTakeover never writes host settings. Force only overrides an existing
// restorable HTTP(S) proxy, not missing evidence, PAC, or unknown formats.
func PrepareTakeover(ctx context.Context, service string, endpoint Endpoint, force bool) (*Takeover, error) {
	if endpoint.Authenticated() {
		return nil, ErrAuthUnsupported
	}
	endpoint, err := normalizeEndpoint(endpoint, false)
	if err != nil {
		return nil, err
	}
	snapshot, err := captureTarget(ctx, strings.TrimSpace(service))
	if err != nil {
		return nil, fmt.Errorf("无法确认系统代理原状态，未接管: %w", err)
	}
	return planTakeover(snapshot, endpoint, force)
}

func planTakeover(snapshot Snapshot, endpoint Endpoint, force bool) (*Takeover, error) {
	if len(snapshot.Services) != 1 {
		return nil, ErrServiceNotFound
	}
	if err := validateSnapshot(snapshot); err != nil {
		return nil, err
	}
	state := snapshot.Services[0]
	switch {
	case !slices.Equal(state.Bypass, normalizeBypass(state.Bypass)):
		return nil, fmt.Errorf("无法无损保留代理绕过列表，未接管: %w", ErrDetectFailed)
	case authRequired(state):
		return nil, fmt.Errorf("原代理使用认证，无法无损恢复，未接管: %w", ErrAuthNotRestorable)
	case state.OtherProxy != "":
		return nil, fmt.Errorf("无法安全接管 %s 设置（%s），不会覆盖: %w", state.Service, state.OtherProxy, ErrConflict)
	case !force && (state.HTTP.Enabled || state.HTTPS.Enabled || state.Mode == "manual"):
		return nil, fmt.Errorf("%s 已启用手动代理，未接管；确认替换请用 --system-force: %w", state.Service, ErrConflict)
	}
	owned := state
	owned.Bypass = slices.Clone(state.Bypass)
	for _, local := range []string{"127.0.0.1", "localhost", "::1"} {
		if !slices.ContainsFunc(owned.Bypass, func(v string) bool { return strings.EqualFold(v, local) }) {
			owned.Bypass = append(owned.Bypass, local)
		}
	}
	if snapshot.Scope == ScopeLinuxGNOMESettings {
		owned.Mode = "manual"
	}
	t := &Takeover{before: snapshot, owned: owned, options: ApplyOptions{
		Service: state.Service, Bypass: owned.Bypass, expected: &state,
	}}
	t.setEndpoint(endpoint)
	return t, nil
}

func (t *Takeover) setEndpoint(endpoint Endpoint) {
	t.options.HTTP, t.options.HTTPS = endpoint, endpoint
	t.owned.HTTP = ProxyState{Enabled: true, Host: endpoint.Host, Port: endpoint.Port}
	t.owned.HTTPS = t.owned.HTTP
	if t.before.Scope == ScopeWindowsWinINET {
		t.owned.WinServer = windowsProxyServerValue(t.owned.HTTP, t.owned.HTTPS)
	}
}

// ApplyEndpoint binds a verified plan to the actual loopback listener. Keep
// the original baseline even across lease rebuilds: --system-force is not
// permission to replace a different proxy that appeared after preflight.
// The CLI serializes ApplyEndpoint and Restore for this session.
func (t *Takeover) ApplyEndpoint(ctx context.Context, endpoint Endpoint) (Result, error) {
	if endpoint.Authenticated() {
		return Result{}, ErrAuthUnsupported
	}
	endpoint, err := normalizeEndpoint(endpoint, false)
	if err != nil {
		return Result{}, err
	}
	t.setEndpoint(endpoint)
	return t.Apply(ctx, false)
}

func checkExpected(live ServiceState, expected *ServiceState) error {
	if expected == nil {
		return nil
	}
	if live.Service != expected.Service || live.Device != expected.Device || live.HardwarePort != expected.HardwarePort ||
		live.Mode != expected.Mode || live.OtherProxy != expected.OtherProxy || live.WinServer != expected.WinServer ||
		live.HTTP != expected.HTTP || live.HTTPS != expected.HTTPS || !slices.Equal(live.Bypass, expected.Bypass) {
		return fmt.Errorf("%s 当前设置与预期不符，无法确认归属: %w", expected.Service, ErrStateChanged)
	}
	return nil
}

func (t *Takeover) observe(ctx context.Context) (ServiceState, error) {
	s, err := captureTarget(ctx, t.owned.Service)
	if err != nil {
		return ServiceState{}, fmt.Errorf("无法读取 %s 系统代理，未判定归属: %w", t.owned.Service, err)
	}
	return s.Services[0], nil
}

// Apply checks the readback, not just the command exit status. A failed write
// may have changed only a prefix of the plan. Never unconditionally replay the
// snapshot in that case, or attribute read errors to another application.
func (t *Takeover) Apply(ctx context.Context, dryRun bool) (Result, error) {
	options := t.options
	options.DryRun = dryRun
	result, err := Apply(ctx, options)
	if dryRun || err != nil && len(result.Actions) == 0 {
		return result, err
	}
	var attempted []Action
	if err != nil {
		attempted = result.Actions
	} else {
		var live ServiceState
		live, err = t.observe(ctx)
		if err == nil {
			err = checkExpected(live, &t.owned)
		}
		if err == nil {
			return result, nil
		}
	}
	recovery, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, restoreErr := t.restore(recovery, attempted)
	return result, errors.Join(err, restoreErr)
}

// Restore only undoes settings that still match this invocation.
func (t *Takeover) Restore(ctx context.Context) (Result, error) {
	return t.restore(ctx, nil)
}

func (t *Takeover) restore(ctx context.Context, attempted []Action) (Result, error) {
	current, err := t.observe(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("未恢复，请手动核对: %w", err)
	}
	old := t.before.Services[0]
	if checkExpected(current, &old) == nil || checkExpected(current, t.options.expected) == nil {
		t.options.expected = &current
		return Result{Scope: t.before.Scope, Platform: t.before.Platform}, nil
	}
	if !t.canRestore(current, attempted) {
		return Result{}, fmt.Errorf("%s 设置与本次写入不符，已跳过恢复，请手动核对: %w", old.Service, ErrStateChanged)
	}
	result, err := Restore(ctx, t.before, RestoreOptions{Service: old.Service, expected: &current})
	if err != nil {
		return result, fmt.Errorf("系统代理恢复未完成，请手动核对: %w", err)
	}
	live, err := t.observe(ctx)
	if err != nil {
		return result, err
	}
	actual := live
	// networksetup cannot clear an originally blank endpoint. Confirm the
	// disabled state, but do not mask changes to a previously saved endpoint.
	if t.before.Scope == ScopeMacOSNetworksetup {
		if !old.HTTP.Enabled && old.HTTP.Host == "" && !live.HTTP.Enabled && live.HTTP.Host == t.owned.HTTP.Host && live.HTTP.Port == t.owned.HTTP.Port {
			live.HTTP.Host, live.HTTP.Port = "", old.HTTP.Port
		}
		if !old.HTTPS.Enabled && old.HTTPS.Host == "" && !live.HTTPS.Enabled && live.HTTPS.Host == t.owned.HTTPS.Host && live.HTTPS.Port == t.owned.HTTPS.Port {
			live.HTTPS.Host, live.HTTPS.Port = "", old.HTTPS.Port
		}
	}
	if err := checkExpected(live, &old); err != nil {
		return result, err
	}
	// Include any confirmed dormant endpoint in the next comparison, not
	// in the original snapshot we intend to restore.
	t.options.expected = &actual
	return result, nil
}

// An individual platform command can fail before or after changing a value.
// Only these two ordered prefixes are eligible for partial rollback. A failed
// readback after successful commands is NOT evidence of a partial write.
type applyProjector interface {
	projectApply(*ServiceState, ServiceState, Action) bool
}

func (t *Takeover) canRestore(live ServiceState, attempted []Action) bool {
	projector, ok := currentBackend().(applyProjector)
	if len(attempted) == 0 || !ok {
		return checkExpected(live, &t.owned) == nil
	}
	expected := *t.options.expected
	for i, action := range attempted {
		if i == len(attempted)-1 && checkExpected(live, &expected) == nil {
			return true
		}
		if !projector.projectApply(&expected, t.owned, action) {
			return false
		}
	}
	return checkExpected(live, &expected) == nil
}

func windowsProxyServerValue(httpState, httpsState ProxyState) string {
	var parts []string
	if httpState.Enabled {
		parts = append(parts, "http="+net.JoinHostPort(httpState.Host, strconv.Itoa(httpState.Port)))
	}
	if httpsState.Enabled {
		parts = append(parts, "https="+net.JoinHostPort(httpsState.Host, strconv.Itoa(httpsState.Port)))
	}
	return strings.Join(parts, ";")
}
