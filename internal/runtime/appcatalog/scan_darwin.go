//go:build darwin

package appcatalog

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/madou1217/ai_home/application/launcher"
)

const (
	darwinMaxDepth        = 3
	darwinMaxPlistBytes   = 1 << 20
	darwinPlatformString  = "darwin"
	darwinMetadataWorkers = 6
)

func platformSupported() bool {
	return true
}

type darwinBundle struct {
	path, realPath string
}

func scanApps(ctx context.Context) ([]launcher.App, error) {
	roots := darwinScanRoots()
	seenRealApp := make(map[string]struct{}, 128)
	visitedDirs := make(map[string]struct{}, 64)
	bundles := make([]darwinBundle, 0, 128)

	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if ctx.Err() != nil || depth > darwinMaxDepth {
			return
		}
		realDir, err := filepath.EvalSymlinks(dir)
		if err != nil || realDir == "" {
			realDir = filepath.Clean(dir)
		}
		if _, visited := visitedDirs[realDir]; visited {
			return
		}
		visitedDirs[realDir] = struct{}{}

		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if ctx.Err() != nil {
				return
			}
			name := entry.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			fullPath := filepath.Join(dir, name)
			isDir := entry.IsDir()
			if !isDir && entry.Type()&os.ModeSymlink != 0 {
				if info, statErr := os.Stat(fullPath); statErr == nil && info.IsDir() {
					isDir = true
				}
			}
			if !isDir {
				continue
			}
			if hasAppBundleSuffix(name) {
				// The parent has already been resolved. Only the last path
				// component can still introduce a symlink.
				realPath := filepath.Join(realDir, name)
				if entry.Type()&os.ModeSymlink != 0 {
					if resolved, err := filepath.EvalSymlinks(fullPath); err == nil {
						realPath = resolved
					}
				}
				if _, dup := seenRealApp[realPath]; dup {
					continue
				}
				seenRealApp[realPath] = struct{}{}
				bundles = append(bundles, darwinBundle{fullPath, realPath})
				// Never recurse inside a .app bundle.
				continue
			}
			if depth < darwinMaxDepth {
				walk(fullPath, depth+1)
			}
		}
	}

	for _, root := range roots {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		walk(root, 1)
	}
	return readDarwinBundles(ctx, bundles)
}

// Keep discovery and first-path-wins deduplication deterministic. Plist reads
// are independent: overlap cold disk waits without starting one worker per app.
func readDarwinBundles(ctx context.Context, bundles []darwinBundle) ([]launcher.App, error) {
	apps := make([]launcher.App, len(bundles))
	jobs := make(chan int)
	var workers sync.WaitGroup
	for range min(len(bundles), darwinMetadataWorkers) {
		workers.Go(func() {
			for i := range jobs {
				bundle := bundles[i]
				meta := readDarwinAppPlist(bundle.path)
				if meta.isBackgroundHelper() {
					continue
				}
				name := darwinBundleBaseName(filepath.Base(bundle.path))
				aliases := append(meta.Names, readDarwinLocalizedNames(bundle.path)...)
				app := launcher.App{
					ID:   launcher.AppID(darwinPlatformString, bundle.realPath),
					Name: name, Subtitle: bundle.path, Path: bundle.path,
					Kind: launcher.KindApp, Icon: bundle.path,
					Aliases: filterDarwinAppAliases(aliases, name),
				}
				if info, err := os.Stat(bundle.realPath); err == nil {
					app.ModifiedAtMs = info.ModTime().UnixMilli()
				}
				apps[i] = app
			}
		})
	}
dispatch:
	for i := range bundles {
		select {
		case jobs <- i:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(jobs)
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err // never persist a partial catalog
	}
	return slices.DeleteFunc(apps, func(app launcher.App) bool { return app.ID == "" }), nil
}

func darwinScanRoots() []string {
	roots := []string{
		"/Applications",
		"/System/Applications",
		"/System/Applications/Utilities",
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		roots = append(roots, filepath.Join(home, "Applications"))
	}
	return roots
}

func hasAppBundleSuffix(name string) bool {
	return len(name) > 4 && strings.EqualFold(name[len(name)-4:], ".app")
}

func darwinBundleBaseName(dirName string) string {
	if hasAppBundleSuffix(dirName) {
		return dirName[:len(dirName)-4]
	}
	return dirName
}

func readDarwinAppPlist(bundlePath string) infoPlistMeta {
	plistPath := filepath.Join(bundlePath, "Contents", "Info.plist")
	f, err := os.Open(plistPath)
	if err != nil {
		return infoPlistMeta{}
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, darwinMaxPlistBytes))
	if err != nil {
		return infoPlistMeta{}
	}
	return parseInfoPlist(data)
}

func readDarwinLocalizedNames(bundlePath string) []string {
	lprojDirs := []string{"zh_CN.lproj", "zh-Hans.lproj", "zh.lproj"}
	for _, dir := range lprojDirs {
		stringsPath := filepath.Join(bundlePath, "Contents", "Resources", dir, "InfoPlist.strings")
		f, err := os.Open(stringsPath)
		if err != nil {
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(f, darwinMaxPlistBytes))
		_ = f.Close()
		if readErr != nil || len(data) == 0 {
			continue
		}
		if names := parseInfoPlistStrings(data); len(names) > 0 {
			return names
		}
	}
	return nil
}

func filterDarwinAppAliases(raw []string, primaryName string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := map[string]struct{}{
		strings.ToLower(strings.TrimSpace(primaryName)): {},
	}
	aliases := make([]string, 0, min(len(raw), launcher.MaxAliases))
	for _, candidate := range raw {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		aliases = append(aliases, trimmed)
		if len(aliases) >= launcher.MaxAliases {
			break
		}
	}
	if len(aliases) == 0 {
		return nil
	}
	return aliases
}
