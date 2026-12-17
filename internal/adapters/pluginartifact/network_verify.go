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
	options.RequireSigned = true
	options.AllowUntrusted = false
	_, err := verifyInstalledArtifact(home, digest, artifact, directory, manifest, options)
	return err
}

// Shared admission check for capabilities which need immutable package files.
func verifyInstalledArtifact(home, digest, artifact, directory string, manifest map[string]any, options AcceptOptions) (inspectedArtifact, error) {
	if home == "" || !sha256Pattern.MatchString(digest) {
		return inspectedArtifact{}, pluginerr.New(codePackageDigestInvalid, "invalid installed plugin artifact")
	}
	expectedArtifact := filepath.Join(home, "plugins", "accepted", digest+".aih-plugin")
	expectedDirectory := filepath.Join(home, "plugins", "extracted", digest)
	if filepath.Clean(artifact) != expectedArtifact || filepath.Clean(directory) != expectedDirectory {
		return inspectedArtifact{}, pluginerr.New(codePackagePathInvalid, "installed plugin artifact path mismatch")
	}
	info, err := os.Lstat(artifact)
	if err != nil || !info.Mode().IsRegular() {
		return inspectedArtifact{}, pluginerr.New(codePackageMissing, "plugin artifact unavailable")
	}
	if info.Size() > plugincontract.MaxPackageBytes {
		return inspectedArtifact{}, pluginerr.New(codePackageBytesLimit, "plugin artifact too large")
	}
	f, err := os.Open(artifact)
	if err != nil {
		return inspectedArtifact{}, err
	}
	actual, hashErr := sha256Range(f, 0, info.Size())
	_ = f.Close()
	if hashErr != nil || actual != digest {
		return inspectedArtifact{}, pluginerr.New(codePackageDigestMismatch, "plugin artifact digest mismatch")
	}
	inspected, err := inspectArtifact(artifact, home, options)
	if err != nil {
		return inspectedArtifact{}, err
	}
	a, err := canonicalInstalledManifest(inspected.manifest)
	if err != nil {
		return inspectedArtifact{}, err
	}
	// Older Node installs omitted the default kind. Apply the same contract
	// normalization to the registered manifest; do not ignore semantic differences.
	registered, err := ValidateManifest(manifest, manifestOptions(options))
	if err != nil {
		return inspectedArtifact{}, err
	}
	b, err := canonicalInstalledManifest(registered)
	if err != nil || !bytes.Equal(a, b) {
		return inspectedArtifact{}, pluginerr.New(codePackageMetadataInvalid, "installed plugin manifest mismatch")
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
			return pluginerr.New(codePackagePathInvalid, "unexpected plugin file")
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() != record.Size {
			return pluginerr.New(codePackageDigestMismatch, "plugin file size or type mismatch")
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		hash, hashErr := sha256Range(f, 0, record.Size)
		_ = f.Close()
		if hashErr != nil || hash != record.SHA256 {
			return pluginerr.New(codePackageDigestMismatch, "plugin file digest mismatch")
		}
		seen++
		return nil
	})
	if err != nil {
		return inspectedArtifact{}, err
	}
	if seen != len(expected) {
		return inspectedArtifact{}, pluginerr.New(codePackageDigestMismatch, "plugin files missing")
	}
	return inspected, nil
}

// Normalize typed permission structs and JSON-decoded maps to the same bytes.
func canonicalInstalledManifest(manifest map[string]any) ([]byte, error) {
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
