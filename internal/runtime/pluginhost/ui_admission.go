package pluginhost

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"github.com/madou1217/ai_home/internal/adapters/pluginartifact"
	"github.com/madou1217/ai_home/internal/pluginerr"
)

// Authorize from the installed record, not an identifier supplied by the
// browser. Revisit the trust root on recovery as well as explicit activation.
func (p *ControlPreparer) prepareViewInstance(doc rawControlDoc, spec *PluginSpec, probe func() string) error {
	spec.bridgeAdmission = nil // A failed re-prepare must not retain a previous preparation scope.
	isUI := false
	for _, entry := range mapSlice(spec.Manifest, "contributes") {
		if stringField(entry, "capability") == "ui" {
			isUI = true
			break
		}
	}
	perms, _ := spec.Manifest["permissions"].(map[string]any)
	fs, _ := perms["filesystem"].(map[string]any)
	read, _ := fs["read"].([]any)
	write, _ := fs["write"].([]any)
	wantsState := spec.Runtime == "process" && (slices.Contains(read, any("state")) || slices.Contains(write, any("state")))
	wantsSnapshot := processSnapshotDeclared(spec.Manifest)
	wantsBridge := processBridgeDeclared(spec.Manifest)
	wantsBroker := wantsSnapshot || wantsBridge
	if !isUI && !wantsState && !wantsBroker {
		return nil
	}
	record := findInstalledRecord(doc.installedMaps, spec.PluginID, spec.Version)
	signature, _ := record["signature"].(map[string]any)
	if !isUI && stringField(signature, "status") != "signed" {
		if wantsBroker {
			return pluginerr.New("plugin_signature_required", "宿主能力代理需要既有受信制品签名")
		}
		return nil
	}
	options := pluginartifact.AcceptOptions{HostVersion: p.hostVersion, NodeVersion: p.nodeVersion, ProbeNodeVersion: probe}
	optedIn, optInErr := pluginartifact.UIArtifactOptIn(p.aiHomeDir, spec.Digest, stringField(record, "artifact"), spec.Directory)
	if optInErr != nil {
		return optInErr
	}
	if !optedIn {
		if (!wantsState && !wantsBroker) || stringField(signature, "status") != "signed" {
			return nil
		}
	}
	views, err := pluginartifact.VerifyInstalledViews(p.aiHomeDir, spec.Digest, stringField(record, "artifact"), spec.Directory, spec.Manifest, options)
	if err != nil {
		return err
	}
	if views.Publisher == "" || (!wantsState && !wantsBroker && len(views.Entries) == 0) {
		if wantsBroker {
			return pluginerr.New("plugin_host_permission_denied", "宿主能力代理未获得受信制品绑定")
		}
		return nil
	}
	inst := findInstanceRecord(doc.instances, spec.InstanceID)
	if (wantsBridge || hasDeclaredPermissions(spec.Manifest)) && (inst["permissionsAcceptedAt"] == nil || stringField(inst, "permissionsAcceptedFingerprint") != pluginartifact.PermissionFingerprint(spec.Manifest)) {
		return pluginerr.New(CodePermissionsUnacknowledged, "插件权限已变化，请重新确认")
	}
	spec.views = views
	if wantsSnapshot {
		spec.brokerAdmission = &processBrokerAdmission{
			home: p.aiHomeDir, publisher: views, digest: spec.Digest,
			instance: spec.InstanceID, plugin: spec.PluginID, version: spec.Version,
			fingerprint: pluginartifact.PermissionFingerprint(spec.Manifest),
		}
	}
	if wantsBridge {
		artifact := processBrokerAdmission{
			home: p.aiHomeDir, publisher: views, digest: spec.Digest,
			instance: spec.InstanceID, plugin: spec.PluginID, version: spec.Version,
			fingerprint: pluginartifact.PermissionFingerprint(spec.Manifest),
		}
		if err := prepareProcessBridgeAdmission(spec, artifact, stringField(inst, "permissionsAcceptedFingerprint")); err != nil {
			return err
		}
	}
	if !wantsState {
		return nil
	}
	// A new signing key cannot adopt the previous key's data by reusing its
	// keyId. Only host-generated hex names are used for instance directories.
	key, _ := json.Marshal([]string{views.Publisher, spec.PluginID, spec.InstanceID})
	digest := sha256.Sum256(key)
	dir := p.aiHomeDir
	for _, part := range []string{"plugins", "state", hex.EncodeToString(digest[:])} {
		dir = filepath.Join(dir, part)
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return pluginerr.New("plugin_state_unavailable", "无法创建插件状态目录")
		}
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return pluginerr.New("plugin_state_unavailable", "插件状态目录无效")
		}
	}
	spec.StateDir = dir
	return nil
}
