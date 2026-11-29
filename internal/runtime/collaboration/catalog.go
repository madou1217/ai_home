// Package collaboration provides the local, explicitly enrolled session
// communication endpoint. Inference routing and native lifecycle stay outside it.
package collaboration

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"

	"github.com/madou1217/ai_home/internal/runtime/providercli"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/apps"

	"github.com/madou1217/ai_home/core/harnesses"
	"github.com/madou1217/ai_home/core/providers"
)

// Entry is an inventory record, not evidence of live session or push capability.
type Entry struct {
	ID              string `json:"id"`
	Family          string `json:"family"`
	Binary          string `json:"binary"`
	BinaryOnPath    bool   `json:"binaryOnPath"`
	BinaryAvailable bool   `json:"binaryAvailable"`
	CrossProvider   bool   `json:"crossProvider"`
	External        bool   `json:"external"`
}

func Catalog() []Entry {
	var out []Entry
	for _, p := range providers.BuiltinManifest().Providers {
		binary := p.CLI.BinaryName
		if binary == "" {
			binary = p.ID
		}
		resolved := apps.ResolveProviderCLIPath(p.ID, apps.Options{})
		if providercli.UsesDesktopBundledRuntime(p.ID) {
			// Do not accept an unrelated standalone CodeBuddy as a WorkBuddy runtime.
			resolved = ""
			home, _ := os.UserHomeDir()
			if launch, err := providercli.ResolveLaunchBinary(p.ID, binary, home, runtime.GOOS); err == nil && len(launch.PrefixArgs) > 0 {
				resolved = launch.PrefixArgs[0]
			}
		}
		if resolved != "" {
			binary = filepath.Base(resolved)
		}
		_, err := exec.LookPath(binary)
		onPath := err == nil && !providercli.UsesDesktopBundledRuntime(p.ID)
		out = append(out, Entry{ID: p.ID, Family: p.Family, Binary: binary, BinaryOnPath: onPath, BinaryAvailable: resolved != "", CrossProvider: harnesses.SupportsCrossProvider(p.ID)})
	}
	for _, h := range harnesses.List() {
		_, err := exec.LookPath(h.BinaryName)
		out = append(out, Entry{ID: h.ID, Family: h.ManagedAppID, Binary: h.BinaryName, BinaryOnPath: err == nil, BinaryAvailable: err == nil, CrossProvider: h.SupportsCrossProvider, External: true})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func knownHarness(id string) bool {
	for _, p := range providers.BuiltinManifest().Providers {
		if p.ID == id {
			return true
		}
	}
	for _, h := range harnesses.List() {
		if h.ID == id {
			return true
		}
	}
	return false
}
