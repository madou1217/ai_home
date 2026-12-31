package pluginhost

import (
	"context"
	"encoding/json"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/pluginartifact"
)

// Fields are guarded by proc.stateMu; the immutable artifact/config copies and
// original resources never derive authority from plugin input or identifiers.
type processBridgeController struct {
	proc          *processPlugin
	admission     *processBridgeAdmission
	service       *processBridgeService
	probe         *processBridgeClient
	published     bool
	operating     bool
	contributions map[string]bool
	version       string
}

func newProcessBridgeController(proc *processPlugin, spec PluginSpec) (*processBridgeController, error) {
	a := spec.bridgeAdmission
	if a == nil || spec.Runtime != "process" || a.artifact.digest != spec.Digest || a.artifact.instance != spec.InstanceID ||
		a.artifact.plugin != spec.PluginID || a.artifact.version != spec.Version || a.artifact.fingerprint == "" ||
		a.artifact.fingerprint != pluginartifact.PermissionFingerprint(spec.Manifest) || !a.artifact.publisher.Trusted(a.artifact.home) {
		return nil, brokerError("plugin_host_permission_denied")
	}
	ceiling, err := pluginartifact.DeclaredProxyBridgePermission(spec.Manifest)
	if err != nil || ceiling == nil {
		return nil, brokerError("plugin_host_permission_denied")
	}
	copyAdmission := *a
	copyAdmission.ceiling = ceiling
	copyAdmission.artifact.publisher.Entries = nil
	if a.config.static != nil {
		static := *a.config.static
		copyAdmission.config.static = &static
	}
	b := &processBridgeController{proc: proc, admission: &copyAdmission, version: spec.Version, contributions: make(map[string]bool)}
	for _, entry := range mapSlice(spec.Manifest, "contributes") {
		if stringField(entry, "capability") == NetworkConnectorCapability {
			b.contributions[stringField(entry, "id")] = true
		}
	}
	if len(b.contributions) != 1 {
		return nil, brokerError("plugin_host_permission_unsupported")
	}
	return b, nil
}

func (b *processBridgeController) current(epoch uint64) bool {
	b.proc.stateMu.Lock()
	valid := b.published && b.proc.bridge == b && b.proc.brokerPublished && !b.proc.brokerClosed &&
		!b.proc.closed && !b.proc.retirementRequired && (epoch == 0 || epoch == b.proc.brokerEpoch)
	artifact := b.admission.artifact
	b.proc.stateMu.Unlock()
	// Trust-store IO is outside all process/host/runtime/state locks.
	return valid && artifact.publisher.Trusted(artifact.home)
}

func (b *processBridgeController) beginOperation() error {
	if !b.current(0) {
		return brokerError("plugin_host_parent_expired")
	}
	b.proc.stateMu.Lock()
	defer b.proc.stateMu.Unlock()
	if b.operating {
		return brokerError("plugin_host_broker_busy")
	}
	b.operating = true
	return nil
}

func (b *processBridgeController) endOperation() {
	b.proc.stateMu.Lock()
	b.operating = false
	b.proc.stateMu.Unlock()
	b.proc.reconcileBrokers()
}

func (b *processBridgeController) start(ctx context.Context) error {
	b.proc.stateMu.Lock()
	previous, admission, epoch := b.service, b.admission, b.proc.brokerEpoch
	b.proc.stateMu.Unlock()
	if previous != nil {
		previous.mu.Lock()
		listening := previous.phase == "listening" && previous.ctx.Err() == nil
		previous.mu.Unlock()
		if listening && b.current(epoch) {
			return nil
		}
		if !previous.collected() {
			return brokerError("plugin_host_broker_retirement_unknown")
		}
	}
	s, err := beginProcessBridgeService(ctx, admission, func() bool { return b.current(epoch) }, func(*processBridgeService) { b.proc.reconcileBrokers() })
	if err != nil {
		return err
	}
	b.proc.stateMu.Lock()
	b.service = s // Register exact original owner before native Listen starts.
	b.proc.stateMu.Unlock()
	go s.run()
	return s.waitReady(ctx)
}

func (b *processBridgeController) stop(ctx context.Context) error {
	b.proc.stateMu.Lock()
	s, probe := b.service, b.probe
	b.proc.stateMu.Unlock()
	var err error
	if s != nil {
		err = s.stopWait(ctx)
	}
	if probe != nil {
		probe.stop()
		select {
		case <-probe.done:
			if !probe.collected() {
				err = brokerError("plugin_host_broker_retirement_unknown")
			}
		case <-ctx.Done():
			err = brokerError("plugin_host_broker_retirement_unknown")
		}
	}
	return err
}

func (b *processBridgeController) lifecycle(ctx context.Context, method string) error {
	if method == "retiring" {
		b.proc.stateMu.Lock()
		b.published = false
		b.proc.stateMu.Unlock()
		return b.stop(ctx)
	}
	if method != "published" {
		return nil
	}
	b.proc.stateMu.Lock()
	b.published = true
	config := b.admission.config
	b.proc.stateMu.Unlock()
	if !b.current(0) {
		return brokerError("plugin_host_parent_expired")
	}
	if !config.autoStart || (config.static == nil && config.upstreamRef == "") {
		return nil // Explicit unconfigured/stopped, never a fabricated listener.
	}
	if err := b.beginOperation(); err != nil {
		return err
	}
	defer b.endOperation()
	return b.start(ctx)
}

// Caller holds proc.stateMu. Only state/receipts are inspected, never native IO.
func (b *processBridgeController) pendingLocked(retiring bool) bool {
	if b.operating {
		return true
	}
	if b.probe != nil && !b.probe.collected() {
		return true
	}
	if s := b.service; s != nil && !s.collected() {
		return retiring || s.ctx.Err() != nil || channelDone(s.done)
	}
	return false
}

func (proc *processPlugin) stopBridge(ctx context.Context) {
	if proc.bridge != nil {
		proc.stateMu.Lock()
		proc.bridge.published = false
		proc.stateMu.Unlock()
		_ = proc.bridge.stop(ctx) // Complete original receipt remains in controller.
	}
}

func (b *processBridgeController) invoke(ctx context.Context, contribution string, value any, timeout time.Duration) (json.RawMessage, error) {
	if !b.contributions[contribution] || !b.current(0) {
		return nil, brokerError("plugin_host_permission_denied")
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return b.invokeConnector(ctx, value)
}
