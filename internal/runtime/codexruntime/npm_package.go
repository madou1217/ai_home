package codexruntime

import (
	"errors"
	"fmt"
	"github.com/madou1217/ai_home/internal/runtime/installpath"
	"os"
	"path/filepath"
)

// NativeFromPackageDir validates a manager-owned @openai/codex JS package,
// follows its exact platform alias, and returns the native executable without
// invoking Node or the package manager. pnpm uses symlinks into its virtual
// store; each real package is opened independently, with the executable
// confined to that package's own vendor directory.
func NativeFromPackageDir(pkg string) (string, error) {
	host, triple, exe, err := npmHost()
	if err != nil {
		return "", err
	}
	actual, err := installpath.Resolve(pkg)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(actual)
	if err != nil {
		return "", err
	}
	defer root.Close()
	wrapper, err := readNPMManifest(root, ".")
	if err != nil {
		return "", err
	}
	if wrapper.Name != "@openai/codex" || len(wrapper.Version) > 256 || !npmExactVersion.MatchString(wrapper.Version) {
		return "", errors.New("invalid official Codex npm package")
	}
	name := "@openai/codex-" + host
	version := wrapper.Version + "-" + host
	alias := "npm:@openai/codex@" + version
	if declared, ok := wrapper.OptionalDependencies[name]; ok {
		if declared != alias {
			return "", fmt.Errorf("Codex platform dependency %s is not pinned to %s", name, version)
		}
		candidates := []string{filepath.Join(actual, "node_modules", filepath.FromSlash(name)), filepath.Join(filepath.Dir(actual), "codex-"+host)}
		if actual != pkg {
			candidates = append(candidates, filepath.Join(filepath.Dir(pkg), "codex-"+host))
		}
		for _, path := range candidates {
			if _, e := os.Lstat(path); errors.Is(e, os.ErrNotExist) {
				continue
			} else if e != nil {
				return "", e
			}
			platform, err := installpath.Resolve(path)
			if err != nil {
				return "", err
			}
			platformRoot, err := os.OpenRoot(platform)
			if err != nil {
				return "", err
			}
			defer platformRoot.Close()
			manifest, err := readNPMManifest(platformRoot, ".")
			if err != nil {
				return "", err
			}
			if (manifest.Name != name && manifest.Name != "@openai/codex") || manifest.Version != version {
				return "", fmt.Errorf("Codex platform package %s is invalid for wrapper %s", name, wrapper.Version)
			}
			return nativeFromVendor(platform, platformRoot, ".", triple, exe)
		}
		return "", &MissingPlatformPackageError{InstallSpec: name + "@" + alias}
	}
	return nativeFromVendor(actual, root, ".", triple, exe)
}
