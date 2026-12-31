package pluginhost

import (
	"context"
	"encoding/json"

	"github.com/madou1217/ai_home/application/plugincontrol"
	"github.com/madou1217/ai_home/internal/adapters/pluginstatestore"
	"github.com/madou1217/ai_home/internal/pluginerr"
)

func processBridgeForRoute(snapshot GenerationSnapshot, contribution string) *processBridgeController {
	var host *ProcessHost
	switch actual := snapshot.host.(type) {
	case *HybridHost:
		host = actual.process
	case *ProcessHost:
		host = actual
	default:
		return nil
	}
	proc := host.route(snapshot.Generation, contribution)
	if proc == nil || proc.bridge == nil || !proc.bridge.contributions[contribution] {
		return nil
	}
	return proc.bridge
}

// This is the existing authenticated connector operation's typed adapter, not
// a config-derived grant. The same installed permission fingerprint must
// already be accepted. CAS/revision/private artifact prep/retirement/publication
// use the canonical InstanceOperator; never a second state store or fake consent.
func (s *Service) configureProcessBridge(ctx context.Context, lease *Lease, contribution, action string, input any) (bool, NetworkConnectorOperationResult, error) {
	b := processBridgeForRoute(lease.Snapshot, contribution)
	if b == nil || (action != "configure" && action != "autostart-enable" && action != "autostart-disable") {
		return false, NetworkConnectorOperationResult{}, nil
	}
	if !b.current(0) || s.preparer == nil {
		return true, NetworkConnectorOperationResult{}, brokerError("plugin_host_parent_expired")
	}
	values, ok := input.(map[string]any)
	if !ok || len(values) > 6 {
		return true, NetworkConnectorOperationResult{}, bridgePolicyError()
	}
	if action != "configure" && len(values) != 0 {
		return true, NetworkConnectorOperationResult{}, bridgePolicyError()
	}
	b.proc.stateMu.Lock()
	artifact, ceiling := b.admission.artifact, b.admission.ceiling
	b.proc.stateMu.Unlock()
	doc, err := s.preparer.loadStateDoc(ctx)
	if err != nil {
		return true, NetworkConnectorOperationResult{}, safeBridgeConfigurationError(err)
	}
	instance := findInstanceRecord(doc.instances, artifact.instance)
	installed := findInstalledRecord(doc.installedMaps, artifact.plugin, artifact.version)
	if instance == nil || installed == nil || stringField(instance, "pluginId") != artifact.plugin ||
		stringField(instance, "version") != artifact.version || instance["enabled"] != true ||
		stringField(installed, "digest") != artifact.digest || instance["permissionsAcceptedAt"] == nil ||
		stringField(instance, "permissionsAcceptedFingerprint") != artifact.fingerprint || !b.current(0) {
		return true, NetworkConnectorOperationResult{}, brokerError("plugin_host_permission_denied")
	}
	current, _ := instance["configuration"].(map[string]any)
	configuration := make(map[string]any, len(current)+len(values))
	for key, value := range current {
		configuration[key] = value
	}
	for key, value := range values {
		configuration[key] = value
	}
	if action != "configure" {
		configuration["autoStart"] = action == "autostart-enable"
	}
	if _, err := processBridgeConfigWithin(configuration, ceiling); err != nil {
		return true, NetworkConnectorOperationResult{}, err
	}
	payload, err := json.Marshal(map[string]any{
		"pluginId": artifact.plugin, "version": artifact.version, "instanceId": artifact.instance,
		"configuration": configuration, "acceptPermissions": false,
	})
	if err != nil || len(payload) > 64<<10 {
		return true, NetworkConnectorOperationResult{}, bridgePolicyError()
	}
	store, err := pluginstatestore.NewStore(s.aiHomeDir)
	if err != nil {
		return true, NetworkConnectorOperationResult{}, safeBridgeConfigurationError(err)
	}
	operator, err := plugincontrol.NewInstanceOperator(store, store, s.preparer)
	if err != nil {
		return true, NetworkConnectorOperationResult{}, safeBridgeConfigurationError(err)
	}
	// A generation lease held over its own replacement would block retirement.
	// Release the exact original lease (idempotent) before canonical CAS/activate.
	lease.Release()
	_, err = operator.Apply(ctx, plugincontrol.OperationEnable, artifact.instance, payload, &doc.revision)
	if err != nil {
		// Desired state may already be committed when activation fails. Preserve
		// the actual error boundary; do not undo state or claim the old listener.
		return true, NetworkConnectorOperationResult{}, safeBridgeConfigurationError(err)
	}
	return true, NetworkConnectorOperationResult{OK: true, Changed: true,
		Message: "配置已通过既有实例 CAS 持久化并完成代次发布；未新增权限同意，也未代替应用流量验收"}, nil
}

func safeBridgeConfigurationError(err error) error {
	code := "plugin_proxy_bridge_configuration_failed"
	if actual, ok := pluginerr.From(err); ok {
		code = actual.Code
	}
	return pluginerr.New(code, "桥接配置发布未完成；请查看当前实例配置和原运行代次诊断，未自动回滚已提交状态")
}
