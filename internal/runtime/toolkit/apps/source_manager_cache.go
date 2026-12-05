package apps

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Cache only the compressed verified helper, with a bounded slot per manager
// and supported pnpm global format. It is never an app installation or PATH entry.
func sourceManagerCacheFile(spec sourceManagerArtifact, opts Options) string {
	home := ResolveHostHome(opts)
	if !filepath.IsAbs(home) {
		return ""
	}
	env := resolveEnvMap(opts)
	var cache string
	switch resolvePlatform(opts) {
	case platformMacOS:
		cache = filepath.Join(home, "Library", "Caches")
	case platformWindows:
		cache = nonEmpty(envLookup(env, "LOCALAPPDATA"), filepath.Join(home, "AppData", "Local"))
	default:
		cache = nonEmpty(envLookup(env, "XDG_CACHE_HOME"), filepath.Join(home, ".cache"))
	}
	if !filepath.IsAbs(cache) {
		return ""
	}
	slot := path.Base(spec.name)
	if slot == "pnpm" {
		major, _, _ := strings.Cut(spec.version, ".")
		slot += "-" + major
	}
	ext := ".tgz"
	if strings.HasPrefix(slot, "node-win-") {
		ext = ".zip"
	}
	return filepath.Join(cache, "aih-cli", "installer-archives", slot+ext)
}

func copyVerifiedManager(dst *os.File, src io.Reader, spec sourceManagerArtifact) error {
	if err := dst.Truncate(0); err != nil {
		return err
	}
	if _, err := dst.Seek(0, io.SeekStart); err != nil {
		return err
	}
	const maxCompressed = 96 << 20
	var h hash.Hash = sha512.New()
	expected := spec.integrity
	encode := base64.StdEncoding.EncodeToString
	if v, ok := strings.CutPrefix(spec.integrity, "sha256:"); ok {
		h = sha256.New()
		expected = v
		encode = hex.EncodeToString
	}
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(src, maxCompressed+1))
	if err != nil {
		return err
	}
	if n > maxCompressed || encode(h.Sum(nil)) != expected {
		return fmt.Errorf("%s %s registry artifact integrity mismatch", spec.name, spec.version)
	}
	_, err = dst.Seek(0, io.SeekStart)
	return err
}

func readCachedManager(cache string, dst *os.File, spec sourceManagerArtifact) bool {
	info, err := os.Lstat(cache)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	file, err := os.Open(cache)
	if err != nil {
		return false
	}
	defer file.Close()
	// Copy as well as hash, so a concurrently changed cache cannot alter the
	// verified bytes subsequently opened by the archive extractor.
	return copyVerifiedManager(dst, file, spec) == nil
}

func cacheVerifiedManager(cache string, packed *os.File) {
	if cache == "" {
		return
	}
	dir := filepath.Dir(cache)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".fetch-*")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, io.NewSectionReader(packed, 0, 96<<20))
	closeErr := tmp.Close()
	if err == nil && closeErr == nil {
		_ = os.Rename(tmp.Name(), cache)
	}
}
