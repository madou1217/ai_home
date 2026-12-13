// Package translationbundles contains first-party source shipped in the Go release.
// These are the same independently packable plugins under plugins/translation-*.
package translationbundles

import "embed"

const OwnerPrefix = "aih.bundled.translation."

//go:embed translation-microsoft/plugin.json translation-microsoft/index.js translation-google/plugin.json translation-google/index.js translation-libretranslate/plugin.json translation-libretranslate/index.js translation-deepl/plugin.json translation-deepl/index.js translation-openai/plugin.json translation-openai/index.js translation-anthropic/plugin.json translation-anthropic/index.js translation-openai-compatible/plugin.json translation-openai-compatible/index.js translation-microsoft/descriptor.json translation-google/descriptor.json translation-libretranslate/descriptor.json translation-deepl/descriptor.json translation-openai/descriptor.json translation-anthropic/descriptor.json translation-openai-compatible/descriptor.json
var sources embed.FS

func IDs() []string {
	return []string{"microsoft", "google", "libretranslate", "deepl", "openai", "anthropic", "openai-compatible"}
}

func Read(id, name string) ([]byte, error) {
	return sources.ReadFile("translation-" + id + "/" + name)
}
