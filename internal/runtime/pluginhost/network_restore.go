package pluginhost

import (
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/pluginartifact"
	"github.com/madou1217/ai_home/internal/pluginerr"
)

func (p *ControlPreparer) verifyNetworkRecord(record map[string]any, probe func() string) error {
	manifest, _ := record["manifest"].(map[string]any)
	signature, _ := record["signature"].(map[string]any)
	if stringField(signature, "status") != "signed" {
		return pluginerr.New("plugin_signature_required", "网络能力插件需要受信任签名；请安装已签名版本")
	}
	options := pluginartifact.AcceptOptions{HostVersion: p.hostVersion, NodeVersion: p.nodeVersion, ProbeNodeVersion: probe}
	return pluginartifact.VerifyInstalledNetworkArtifact(p.aiHomeDir, stringField(record, "digest"),
		stringField(record, "artifact"), stringField(record, "directory"), manifest, options)
}

// Recheck network artifacts at each generation construction, including recovery.
// Quarantine only the failing network instance; never rewrite persisted intent.
// Explicitly enabling a failing instance returns an error instead of success.
func (p *ControlPreparer) verifiedHostPlugins(doc rawControlDoc, strictInstance string, probe func() string) ([]PluginSpec, error) {
	specs, err := buildHostPluginsFromDoc(doc)
	if err != nil {
		return nil, err
	}
	verified := make([]PluginSpec, 0, len(specs))
	for _, spec := range specs {
		if reservedTranslationIdentity(spec) {
			if spec.InstanceID == strictInstance {
				return nil, pluginerr.New("translation_plugin_identity_reserved", "内置翻译插件身份由发行版保留")
			}
			if p.onAudit != nil {
				p.onAudit("translation-plugin-quarantined", map[string]any{"pluginId": spec.PluginID, "instanceId": spec.InstanceID, "code": "translation_plugin_identity_reserved"})
			}
			continue
		}
		if pluginartifact.RequiresTrustedNetworkSignature(spec.Manifest) {
			record := findInstalledRecord(doc.installedMaps, spec.PluginID, spec.Version)
			if err := p.verifyNetworkRecord(record, probe); err != nil {
				if p.onAudit != nil {
					p.onAudit("network-plugin-quarantined", map[string]any{"pluginId": spec.PluginID, "version": spec.Version, "instanceId": spec.InstanceID, "code": firstNonEmpty(errorCode(err), "network_verification_failed")})
				}
				if spec.InstanceID == strictInstance {
					return nil, err
				}
				continue
			}
		}
		if err := p.prepareViewInstance(doc, &spec, probe); err != nil {
			if spec.InstanceID == strictInstance {
				return nil, err
			}
			if p.onAudit != nil {
				p.onAudit("plugin-instance-quarantined", map[string]any{"pluginId": spec.PluginID, "instanceId": spec.InstanceID, "code": firstNonEmpty(errorCode(err), "plugin_verification_failed")})
			}
			continue
		}
		if strings.EqualFold(strings.TrimSpace(spec.Runtime), "process") {
			if _, err := processSandboxPolicyFor(spec); err != nil {
				if spec.InstanceID == strictInstance {
					return nil, err
				}
				if p.onAudit != nil {
					p.onAudit("plugin-instance-quarantined", map[string]any{"pluginId": spec.PluginID, "instanceId": spec.InstanceID, "code": firstNonEmpty(errorCode(err), codeProcessSandboxPolicy)})
				}
				continue
			}
		}
		verified = append(verified, spec)
	}
	return verified, nil
}
