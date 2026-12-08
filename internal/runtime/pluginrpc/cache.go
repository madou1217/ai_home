package pluginrpc

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const descriptorCacheFileName = "pluginrpc-descriptors.json"

type cachedDescriptorEntry struct {
	Fingerprint string          `json:"fingerprint"`
	Descriptor  json.RawMessage `json:"descriptor"`
}

type descriptorCacheFile struct {
	Version int                              `json:"version"`
	Entries map[string]cachedDescriptorEntry `json:"entries"`
}

var descriptorCacheMu sync.Mutex

// DescriptorCachePath returns <aiHomeDir>/cache/pluginrpc-descriptors.json.
func DescriptorCachePath(aiHomeDir string) string {
	root := strings.TrimSpace(aiHomeDir)
	if root == "" {
		return ""
	}
	return filepath.Join(root, "cache", descriptorCacheFileName)
}

func manifestFingerprint(manifest Manifest) (string, string, bool) {
	cmdPath := strings.TrimSpace(manifest.Command)
	if cmdPath == "" {
		return "", "", false
	}
	absPath, err := filepath.Abs(cmdPath)
	if err != nil {
		return "", "", false
	}
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() {
		return "", "", false
	}
	key := absPath + "\x00" + strings.Join(manifest.Args, "\x00")
	fp := strconv.FormatInt(info.Size(), 10) + ":" + strconv.FormatInt(info.ModTime().UnixNano(), 10)
	return key, fp, true
}

// ReadCachedDescriptor loads a cached plugin descriptor when the binary's path,
// size, mtime, and args match exactly.
func ReadCachedDescriptor(cachePath string, manifest Manifest, target any) bool {
	if strings.TrimSpace(cachePath) == "" || target == nil {
		return false
	}
	key, fp, ok := manifestFingerprint(manifest)
	if !ok {
		return false
	}
	descriptorCacheMu.Lock()
	defer descriptorCacheMu.Unlock()
	raw, err := os.ReadFile(cachePath)
	if err != nil {
		return false
	}
	var file descriptorCacheFile
	if json.Unmarshal(raw, &file) != nil || file.Version != 1 || file.Entries == nil {
		return false
	}
	entry, exists := file.Entries[key]
	if !exists || entry.Fingerprint != fp || len(entry.Descriptor) == 0 {
		return false
	}
	return json.Unmarshal(entry.Descriptor, target) == nil
}

// WriteCachedDescriptor stores a plugin descriptor atomically so subsequent
// server starts/restarts do not need to fork+exec the plugin just for describe.
func WriteCachedDescriptor(cachePath string, manifest Manifest, descriptor any) {
	trimmed := strings.TrimSpace(cachePath)
	if trimmed == "" || descriptor == nil {
		return
	}
	key, fp, ok := manifestFingerprint(manifest)
	if !ok {
		return
	}
	encoded, err := json.Marshal(descriptor)
	if err != nil || len(encoded) == 0 {
		return
	}
	descriptorCacheMu.Lock()
	defer descriptorCacheMu.Unlock()
	file := descriptorCacheFile{Version: 1, Entries: map[string]cachedDescriptorEntry{}}
	if raw, readErr := os.ReadFile(trimmed); readErr == nil {
		var existing descriptorCacheFile
		if json.Unmarshal(raw, &existing) == nil && existing.Version == 1 && existing.Entries != nil {
			file.Entries = existing.Entries
		}
	}
	if len(file.Entries) > 64 {
		file.Entries = map[string]cachedDescriptorEntry{}
	}
	file.Entries[key] = cachedDescriptorEntry{
		Fingerprint: fp,
		Descriptor:  encoded,
	}
	out, err := json.Marshal(file)
	if err != nil {
		return
	}
	dir := filepath.Dir(trimmed)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp := fmt.Sprintf("%s.tmp.%d", trimmed, os.Getpid())
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, trimmed)
}
