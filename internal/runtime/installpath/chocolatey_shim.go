package installpath

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// ChocolateyShimTarget identifies a ShimGen launcher from its PE resources and
// reads the target embedded in its managed code. A recognized launcher with
// an unknown target still cannot represent an independent installation.
func ChocolateyShimTarget(path string) (target string, shim bool) {
	exe, err := pe.Open(path)
	if err != nil {
		return "", false
	}
	defer exe.Close()
	section := func(name string) []byte {
		sec := exe.Section(name)
		if sec == nil || sec.Size > 4<<20 {
			return nil
		}
		b, err := sec.Data()
		if err != nil {
			return nil
		}
		return b
	}
	encode := func(text string) []byte {
		var out []byte
		for _, c := range utf16.Encode([]rune(text)) {
			out = binary.LittleEndian.AppendUint16(out, c)
		}
		return out
	}
	if !bytes.Contains(section(".rsrc"), encode("ShimGen generated shim - Chocolatey Shim")) {
		return "", false
	}
	code := section(".text")
	_, tail, ok := bytes.Cut(code, encode("Cannot find file at '"))
	if !ok {
		return "", true
	}
	raw, _, ok := bytes.Cut(tail, []byte{'\'', 0})
	if !ok || len(raw) == 0 || len(raw)%2 != 0 || len(raw) > 65534 {
		return "", true
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[i*2:])
	}
	target = string(utf16.Decode(units))
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return filepath.Clean(target), true
}

// ChocolateyCodexPackage matches the portable package named by the embedded
// shim to its receipt and native entry in this manager's selected root.
func ChocolateyCodexPackage(root, target string) string {
	if !filepath.IsAbs(root) || !filepath.IsAbs(target) {
		return ""
	}
	pkgDir := filepath.Join(root, "lib", "codex")
	entry := filepath.Join(pkgDir, "tools", "codex.exe")
	if !strings.EqualFold(filepath.Clean(target), entry) {
		return ""
	}
	actual, err := Resolve(entry)
	actualRoot, rootErr := Resolve(root)
	if err != nil || rootErr != nil || !strings.EqualFold(actual, filepath.Join(actualRoot, "lib", "codex", "tools", "codex.exe")) {
		return ""
	}
	receipt, err := os.Open(filepath.Join(pkgDir, "codex.nuspec"))
	if err != nil {
		return ""
	}
	defer receipt.Close()
	var spec struct {
		ID      string `xml:"metadata>id"`
		Version string `xml:"metadata>version"`
	}
	if xml.NewDecoder(io.LimitReader(receipt, 1<<20)).Decode(&spec) != nil || !strings.EqualFold(spec.ID, "codex") || spec.Version == "" {
		return ""
	}
	native, err := pe.Open(entry)
	if err != nil {
		return ""
	}
	defer native.Close()
	if native.OptionalHeader == nil || native.Machine != pe.IMAGE_FILE_MACHINE_AMD64 && native.Machine != pe.IMAGE_FILE_MACHINE_ARM64 {
		return ""
	}
	return entry
}
