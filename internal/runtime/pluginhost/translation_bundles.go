package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/runtimebin"
	translationbundles "github.com/madou1217/ai_home/plugins"
)

const bundledTranslationPrefix = translationbundles.OwnerPrefix

// Check the same launch inputs as Supervisor without spawning even a version
// probe. This says only that lazy activation can be attempted, not that the
// provider is executable or that its upstream is reachable.
func (r *Runtime) canLoadTranslationBundles() bool {
	r.mu.Lock()
	ready := !r.stopped && (r.state == StateIdle || r.state == StateActive)
	r.mu.Unlock()
	if !ready {
		return false
	}
	if _, err := exec.LookPath(runtimebin.ResolveNode(r.options.NodePath)); err != nil {
		return false
	}
	entry, _ := resolveHostScripts(r.options.RepoRoot, r.options.EntryPath, r.options.HooksPath)
	info, err := os.Stat(entry)
	return err == nil && info.Mode().IsRegular()
}

// The first-party source comes from the compiled release, not from an installed
// plugin claiming a familiar name. Only these specs may use existing credentials.
func materializeTranslationBundles(home string) ([]PluginSpec, string, error) {
	base := filepath.Join(home, "run", "translation-plugins")
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, "", err
	}
	root, err := os.MkdirTemp(base, "release-")
	if err != nil {
		return nil, "", err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(root)
		}
	}()
	specs := make([]PluginSpec, 0, len(translationbundles.IDs()))
	for _, id := range translationbundles.IDs() {
		raw, err := translationbundles.Read(id, "plugin.json")
		if err != nil {
			return nil, "", err
		}
		code, err := translationbundles.Read(id, "index.js")
		if err != nil {
			return nil, "", err
		}
		descriptor, err := translationbundles.Read(id, "descriptor.json")
		if err != nil {
			return nil, "", err
		}
		var manifest map[string]any
		if err = json.Unmarshal(raw, &manifest); err != nil {
			return nil, "", err
		}
		owner := bundledTranslationPrefix + id
		manifest["pluginId"] = owner
		contributions := mapSlice(manifest, "contributes")
		if len(contributions) != 1 || stringField(contributions[0], "capability") != TranslationProviderCapability {
			return nil, "", fmt.Errorf("invalid bundled translation contribution: %s", id)
		}
		contributions[0]["id"] = owner + ".translate"
		contributions[0]["scope"] = map[string]any{"providers": []any{id}}
		encoded, err := json.Marshal(manifest)
		if err != nil {
			return nil, "", err
		}
		dir := filepath.Join(root, id)
		if err = os.Mkdir(dir, 0700); err != nil {
			return nil, "", err
		}
		if err = os.WriteFile(filepath.Join(dir, "plugin.json"), encoded, 0600); err != nil {
			return nil, "", err
		}
		if err = os.WriteFile(filepath.Join(dir, "index.js"), code, 0600); err != nil {
			return nil, "", err
		}
		spec := NewPluginSpec(dir, owner, owner, stringField(manifest, "version"), manifest, nil)
		if err = os.WriteFile(filepath.Join(dir, "descriptor.json"), descriptor, 0600); err != nil {
			return nil, "", err
		}
		sum := sha256.Sum256(append(append(append([]byte(nil), encoded...), code...), descriptor...))
		spec.Digest = hex.EncodeToString(sum[:])
		spec.BundledTranslation = id
		specs = append(specs, spec)
	}
	ok = true
	return specs, root, nil
}

// All generation transitions, including plugin enable/disable and recovery,
// include the activated release plugins. No Node process is started at server
// boot just to advertise translation; activation is lazy.
func (r *Runtime) ensureTranslationBundles(ctx context.Context) (resultErr error) {
	// Healthy requests must not wait behind an unrelated candidate publication.
	// The lease acquired afterwards pins whichever healthy generation is active.
	if r.hasActiveTranslationBundles() {
		return nil
	}
	r.opMu.Lock()
	defer r.opMu.Unlock()
	if r.hasActiveTranslationBundles() {
		return nil
	}
	r.mu.Lock()
	stopped := r.stopped
	pending := r.pending != nil
	r.mu.Unlock()
	if stopped {
		return fmt.Errorf("plugin runtime stopped")
	}
	if pending {
		return fmt.Errorf("plugin publication in progress")
	}
	fresh := len(r.translationBundles) == 0
	defer func() {
		if fresh && resultErr != nil {
			dir := r.translationBundleDir
			r.translationBundles = nil
			r.translationBundleDir = ""
			// A failed candidate must not affect unrelated later plugin publications.
			if dir != "" {
				_ = os.RemoveAll(dir)
			}
		}
	}()
	if fresh {
		specs, dir, err := materializeTranslationBundles(r.options.AIHomeDir)
		if err != nil {
			return err
		}
		r.translationBundles = specs
		r.translationBundleDir = dir
	}
	var desired []PluginSpec
	if fn := r.desiredPluginsFunc(); fn != nil {
		var err error
		desired, err = fn(ctx)
		if err != nil {
			return err
		}
	}
	prepared, err := r.prepareLocked(ctx, desired)
	if err != nil {
		return err
	}
	if _, err = r.activateLocked(ctx, prepared.Ticket); err != nil {
		_ = r.discardLocked(context.Background(), prepared.Ticket)
		return err
	}
	return nil
}

func (r *Runtime) hasActiveTranslationBundles() bool {
	r.mu.Lock()
	snapshot, host, stopped := r.activeSnapshot, r.host, r.stopped
	r.mu.Unlock()
	if stopped || snapshot.Generation == 0 {
		return false
	}
	for id, owner := range snapshot.TranslationOwners {
		if owner.BundledProvider != "" {
			return translationBindingLive(host, snapshot.Generation, id, snapshot.ProcessContributions[id])
		}
	}
	return false
}

func reservedTranslationIdentity(spec PluginSpec) bool {
	if strings.HasPrefix(spec.PluginID, bundledTranslationPrefix) || strings.HasPrefix(spec.InstanceID, bundledTranslationPrefix) {
		return true
	}
	for _, c := range mapSlice(spec.Manifest, "contributes") {
		if strings.HasPrefix(stringField(c, "id"), bundledTranslationPrefix) {
			return true
		}
	}
	return false
}
func (r *Runtime) withTranslationBundles(specs []PluginSpec) ([]PluginSpec, error) {
	for _, spec := range specs {
		if reservedTranslationIdentity(spec) {
			return nil, fmt.Errorf("reserved translation plugin identity")
		}
	}
	if len(r.translationBundles) == 0 {
		return specs, nil
	}
	out := append([]PluginSpec(nil), specs...)
	return append(out, r.translationBundles...), nil
}
