package desktopbuild

import (
	"fmt"
	"os"
	"path/filepath"
)

type quickAsset struct {
	name string
	data []byte
}

// Read the same source assets used by the standalone desktop and browser
// builds. They are hashed and signed inside the native helper's app bundle.
func readQuickAssets(repo string) ([]quickAsset, error) {
	names := []string{"quick.html", "quick.js", "quick.css", "design-tokens.css", "typography.css", "font-ready.js", "fonts/Inter.woff2", "fonts/NotoSansSC.woff2", "fonts/Inter-OFL.txt", "fonts/NotoSansSC-OFL.txt"}
	result := make([]quickAsset, 0, len(names))
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(repo, "lingua", "src", filepath.FromSlash(name)))
		if err != nil {
			return nil, fmt.Errorf("lingua_quick_asset_missing: %s: %w", name, err)
		}
		result = append(result, quickAsset{name: name, data: data})
	}
	return result, nil
}

func writeQuickAssets(root string, assets []quickAsset) error {
	for _, asset := range assets {
		target := filepath.Join(root, filepath.FromSlash(asset.name))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(target, asset.data, 0o600); err != nil {
			return err
		}
	}
	return nil
}
