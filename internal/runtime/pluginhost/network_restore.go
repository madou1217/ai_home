package pluginhost

import (
	"os"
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

// Recheck plugin artifacts and runtime contracts at each generation construction,
// including recovery. Quarantine only the failing instance; never rewrite
// persisted intent. Explicitly enabling a failing instance returns an error.
func (p *ControlPreparer) verifiedHostPlugins(doc rawControlDoc, strictInstance string, probe func() string) ([]PluginSpec, error) {
	manifestOpts := pluginartifact.ManifestOptions{
		HostVersion:      p.hostVersion,
		NodeVersion:      p.nodeVersion,
		ProbeNodeVersion: probe,
	}
	verified := make([]PluginSpec, 0, len(doc.instances))
	for _, inst := range doc.instances {
		enabled, _ := inst["enabled"].(bool)
		if !enabled {
			continue
		}
		instID := stringField(inst, "instanceId")
		pluginID := stringField(inst, "pluginId")
		version := stringField(inst, "version")
		installed, err := selectInstalledMap(doc.installedMaps, pluginID, version)
		if err != nil {
			if instID == strictInstance {
				return nil, err
			}
			if p.onAudit != nil {
				p.onAudit("plugin-instance-quarantined", map[string]any{"pluginId": pluginID, "instanceId": instID, "code": firstNonEmpty(errorCode(err), CodeNotInstalled)})
			}
			continue
		}
		manifest, _ := installed["manifest"].(map[string]any)
		if stringField(manifest, "pluginId") != pluginID || stringField(manifest, "version") != version {
			metaErr := pluginerr.New("plugin_package_metadata_invalid", "安装记录与已签名清单的插件身份或版本不一致")
			if instID == strictInstance {
				return nil, metaErr
			}
			if p.onAudit != nil {
				p.onAudit("plugin-instance-quarantined", map[string]any{"pluginId": pluginID, "instanceId": instID, "code": "plugin_package_metadata_invalid"})
			}
			continue
		}
		directory := stringField(installed, "directory")
		cfg, _ := inst["configuration"].(map[string]any)
		spec := NewPluginSpec(directory, instID, pluginID, version, manifest, cfg)
		spec.Digest = stringField(installed, "digest")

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
			if err := p.verifyNetworkRecord(installed, probe); err != nil {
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
			if err := validateProcessPluginAdmission(spec); err != nil {
				if spec.InstanceID == strictInstance {
					return nil, err
				}
				if p.onAudit != nil {
					p.onAudit("plugin-instance-quarantined", map[string]any{"pluginId": spec.PluginID, "instanceId": spec.InstanceID, "code": firstNonEmpty(errorCode(err), codeProcessSandboxPolicy)})
				}
				continue
			}
		} else {
			if _, vErr := pluginartifact.ValidateManifest(spec.Manifest, manifestOpts); vErr != nil {
				if spec.InstanceID == strictInstance {
					return nil, vErr
				}
				if p.onAudit != nil {
					p.onAudit("plugin-instance-quarantined", map[string]any{"pluginId": spec.PluginID, "instanceId": spec.InstanceID, "code": firstNonEmpty(errorCode(vErr), CodeManifestInvalid)})
				}
				continue
			}
			if info, statErr := os.Stat(spec.EntryPath); statErr != nil || !info.Mode().IsRegular() {
				entryErr := pluginerr.New("plugin_extracted_missing", "插件入口文件缺失："+spec.EntryPath)
				if spec.InstanceID == strictInstance {
					return nil, entryErr
				}
				if p.onAudit != nil {
					p.onAudit("plugin-instance-quarantined", map[string]any{"pluginId": spec.PluginID, "instanceId": spec.InstanceID, "code": "plugin_extracted_missing"})
				}
				continue
			}
		}
		verified = append(verified, spec)
	}
	return verified, nil
}
