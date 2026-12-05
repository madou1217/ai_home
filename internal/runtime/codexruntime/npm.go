package codexruntime

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
)

const npmNumber = "(0|[1-9][0-9]*)"
const npmPrereleaseID = "(0|[1-9][0-9]*|[0-9A-Za-z-]*[A-Za-z-][0-9A-Za-z-]*)"

var npmExactVersion = regexp.MustCompile("^" + npmNumber + `\.` + npmNumber + `\.` + npmNumber +
	"(-" + npmPrereleaseID + `(\.` + npmPrereleaseID + ")*)?" + `(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)

// IsExactNPMVersion accepts registry SemVer versions, excluding tags and ranges.
func IsExactNPMVersion(version string) bool {
	return len(version) <= 256 && npmExactVersion.MatchString(version)
}

type npmManifest struct {
	Name                 string            `json:"name"`
	Version              string            `json:"version"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
}

// MissingPlatformPackageError identifies an absent, exactly pinned official npm
// dependency. An installed package that fails validation must never cause a retry.
type MissingPlatformPackageError struct {
	InstallSpec string
}

func (e *MissingPlatformPackageError) Error() string {
	return "missing official Codex platform dependency " + e.InstallSpec
}

// NativeFromPrefix resolves only the official npm installation layout, not
// executable shell shims. Keeping the entire prefix preserves sibling resources.
func NativeFromPrefix(prefix string) (string, error) {
	host, triple, executable, err := npmHost()
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(prefix)
	if err != nil {
		return "", err
	}
	defer root.Close()
	modules := filepath.Join("lib", "node_modules")
	if runtime.GOOS == "windows" {
		modules = "node_modules"
	}
	pkg := filepath.Join(modules, "@openai", "codex")
	wrapper, err := readNPMManifest(root, pkg)
	if err != nil {
		return "", fmt.Errorf("official Codex npm package: %w", err)
	}
	if wrapper.Name != "@openai/codex" {
		return "", errors.New("official Codex npm package is invalid")
	}

	platformName := "@openai/codex-" + host
	platformVersion := wrapper.Version + "-" + host
	alias := "npm:@openai/codex@" + platformVersion
	declared, hasDeclaration := wrapper.OptionalDependencies[platformName]
	pinned := IsExactNPMVersion(wrapper.Version) && declared == alias
	// Legacy wrappers only own their bundled payload. A hoisted dependency
	// from an unrelated wrapper must not override it.
	if hasDeclaration {
		for _, base := range []string{filepath.Join(pkg, "node_modules"), modules} {
			platformPkg := filepath.Join(base, filepath.FromSlash(platformName))
			if _, err := root.Lstat(platformPkg); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return "", fmt.Errorf("official Codex platform package %s: %w", platformName, err)
			}
			manifest, err := readNPMManifest(root, platformPkg)
			if err != nil {
				return "", fmt.Errorf("official Codex platform package %s: %w", platformName, err)
			}
			if (manifest.Name != "@openai/codex" && manifest.Name != platformName) ||
				!pinned || manifest.Version != platformVersion {
				return "", fmt.Errorf("official Codex platform package %s is invalid for wrapper %s", platformName, wrapper.Version)
			}
			return nativeFromVendor(prefix, root, platformPkg, triple, executable)
		}
	}

	// Older wrappers ship the native payload inside their own package.
	if _, err := root.Lstat(filepath.Join(pkg, "vendor")); err == nil {
		return nativeFromVendor(prefix, root, pkg, triple, executable)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("official Codex bundled payload: %w", err)
	}
	if pinned {
		return "", &MissingPlatformPackageError{InstallSpec: platformName + "@" + alias}
	}
	return "", fmt.Errorf("Codex %s has no bundled native executable or exact official dependency for %s", wrapper.Version, platformName)
}

func npmHost() (host, triple, executable string, err error) {
	var arch, cpu string
	switch runtime.GOARCH {
	case "amd64":
		arch, cpu = "x64", "x86_64"
	case "arm64":
		arch, cpu = "arm64", "aarch64"
	default:
		return "", "", "", fmt.Errorf("unsupported Codex runtime architecture %s", runtime.GOARCH)
	}
	switch runtime.GOOS {
	case "linux":
		return "linux-" + arch, cpu + "-unknown-linux-musl", "codex", nil
	case "darwin":
		return "darwin-" + arch, cpu + "-apple-darwin", "codex", nil
	case "windows":
		return "win32-" + arch, cpu + "-pc-windows-msvc", "codex.exe", nil
	default:
		return "", "", "", fmt.Errorf("unsupported Codex runtime platform %s", runtime.GOOS)
	}
}

func readNPMManifest(root *os.Root, pkg string) (npmManifest, error) {
	var manifest npmManifest
	path := filepath.Join(pkg, "package.json")
	info, err := root.Stat(path)
	if err != nil {
		return manifest, err
	}
	if !info.Mode().IsRegular() || info.Size() > 65536 {
		return manifest, errors.New("invalid npm package manifest")
	}
	f, err := root.Open(path)
	if err != nil {
		return manifest, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil || len(data) > 65536 {
		return manifest, errors.New("cannot read npm package manifest")
	}
	err = json.Unmarshal(data, &manifest)
	return manifest, err
}

func nativeFromVendor(prefix string, root *os.Root, pkg, triple, executable string) (string, error) {
	archRoot := filepath.Join(pkg, "vendor", triple)
	for _, dir := range []string{"bin", "codex"} {
		relative := filepath.Join(archRoot, dir, executable)
		if _, err := root.Lstat(relative); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return "", err
		}
		actual, err := confinedExecutable(prefix, relative)
		if err != nil {
			return "", err
		}
		if !NativeExecutable(actual) {
			return "", errors.New("official Codex native executable is invalid")
		}
		return actual, nil
	}
	return "", fmt.Errorf("official Codex package %s has no native executable for %s", pkg, triple)
}

func NativeExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode()&0o111 == 0) {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [4]byte
	if _, err = io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	switch runtime.GOOS {
	case "windows":
		return string(magic[:2]) == "MZ"
	case "linux":
		return string(magic[:]) == "\x7fELF"
	case "darwin":
		return string(magic[:]) == "\xcf\xfa\xed\xfe" || string(magic[:]) == "\xce\xfa\xed\xfe" || string(magic[:]) == "\xca\xfe\xba\xbe" || string(magic[:]) == "\xbe\xba\xfe\xca"
	}
	return false
}
