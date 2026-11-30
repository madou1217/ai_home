package pluginartifact

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"

	plugincontract "github.com/madou1217/ai_home/contracts/plugins"
	"github.com/madou1217/ai_home/internal/pluginerr"
)

// VerifyInstalledNetworkArtifact rechecks the current publisher trust root and
// exact extracted files before a network plugin is explicitly enabled.
// It never repairs, extracts, or executes a plugin. It is not an OS sandbox.
func VerifyInstalledNetworkArtifact(home, digest, artifact, directory string, manifest map[string]any, options AcceptOptions) error {
	if home == "" || !sha256Pattern.MatchString(digest) {
		return pluginerr.New(codePackageDigestInvalid, "invalid installed network artifact")
	}
	expectedArtifact := filepath.Join(home, "plugins", "accepted", digest+".aih-plugin")
	expectedDirectory := filepath.Join(home, "plugins", "extracted", digest)
	if filepath.Clean(artifact) != expectedArtifact || filepath.Clean(directory) != expectedDirectory {
		return pluginerr.New(codePackagePathInvalid, "installed network artifact path mismatch")
	}
	info, err := os.Lstat(artifact)
	if err != nil || !info.Mode().IsRegular() {
		return pluginerr.New(codePackageMissing, "network artifact unavailable")
	}
	if info.Size() > plugincontract.MaxPackageBytes {
		return pluginerr.New(codePackageBytesLimit, "network artifact too large")
	}
	f, err := os.Open(artifact)
	if err != nil {
		return err
	}
	actual, hashErr := sha256Range(f, 0, info.Size())
	_ = f.Close()
	if hashErr != nil || actual != digest {
		return pluginerr.New(codePackageDigestMismatch, "network artifact digest mismatch")
	}
	options.RequireSigned = true
	options.AllowUntrusted = false
	inspected, err := inspectArtifact(artifact, home, options)
	if err != nil {
		return err
	}
	a, err := canonicalNetworkManifest(inspected.manifest)
	if err != nil {
		return err
	}
	// Older Node installs omitted the default kind. Apply the same contract
	// normalization to the registered manifest; do not ignore semantic differences.
	registered, err := ValidateManifest(manifest, ManifestOptions{HostVersion: options.HostVersion, NodeVersion: options.NodeVersion, Target: options.Target})
	if err != nil {
		return err
	}
	b, err := canonicalNetworkManifest(registered)
	if err != nil || !bytes.Equal(a, b) {
		return pluginerr.New(codePackageMetadataInvalid, "installed network manifest mismatch")
	}
	expected := make(map[string]fileRecord, len(inspected.files))
	for _, record := range inspected.files {
		expected[record.Path] = record
	}
	seen := 0
	err = filepath.WalkDir(directory, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(directory, path)
		if err != nil {
			return err
		}
		record, ok := expected[filepath.ToSlash(relative)]
		if !ok || entry.Type()&os.ModeSymlink != 0 {
			return pluginerr.New(codePackagePathInvalid, "unexpected network plugin file")
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() != record.Size {
			return pluginerr.New(codePackageDigestMismatch, "network plugin file size or type mismatch")
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		hash, hashErr := sha256Range(f, 0, record.Size)
		_ = f.Close()
		if hashErr != nil || hash != record.SHA256 {
			return pluginerr.New(codePackageDigestMismatch, "network plugin file digest mismatch")
		}
		seen++
		return nil
	})
	if err != nil {
		return err
	}
	if seen != len(expected) {
		return pluginerr.New(codePackageDigestMismatch, "network plugin files missing")
	}
	return nil
}

// Normalize typed permission structs and JSON-decoded maps to the same bytes.
func canonicalNetworkManifest(manifest map[string]any) ([]byte, error) {
	raw, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}
