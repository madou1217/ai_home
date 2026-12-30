//go:build linux

package remoteworkspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	claudeaccount "github.com/madou1217/ai_home/core/accounts/claude"
	claudeenv "github.com/madou1217/ai_home/internal/adapters/claude/environment"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"golang.org/x/sys/unix"
)

const claudeProfileAuthLimit = 16 * 1024

// Restricted Claude does not load ordinary user settings. Project only static
// authentication from the dedicated profile, never settings, hooks or tools.
// This snapshot belongs to one controller, not a persisted ConfigDigest or a
// credential-rotation mechanism. No fields may be logged or serialized.
type claudeProfileAuth struct {
	environment []string
	files       claudeAuthFiles
	digest      [sha256.Size]byte
}

type claudeAuthFiles struct {
	home, profile, settings unix.Stat_t
}

func loadClaudeProfileAuth(home string) (*claudeProfileAuth, error) {
	raw, files, err := readClaudeProfileAuth(home)
	if err != nil {
		return nil, err
	}
	values, err := decodeClaudeProfileAuth(raw)
	if err != nil {
		return nil, err
	}
	// Require an explicit endpoint before using the shared value codec; an
	// absent endpoint must never activate its default/ambient endpoint path.
	if values["ANTHROPIC_BASE_URL"] == "" {
		return nil, errors.New("Claude profile requires an explicit authentication endpoint")
	}
	_, apiKey := values["ANTHROPIC_API_KEY"]
	_, token := values["ANTHROPIC_AUTH_TOKEN"]
	if apiKey == token {
		return nil, errors.New("Claude profile requires exactly one static credential")
	}
	auth, err := claudeenv.Decode(values)
	if err != nil {
		return nil, errors.New("invalid Claude profile static authentication")
	}
	encoded, err := claudeenv.Encode(auth)
	if err != nil {
		return nil, errors.New("invalid Claude profile authentication projection")
	}
	credential := "ANTHROPIC_API_KEY"
	if token {
		credential = "ANTHROPIC_AUTH_TOKEN"
	}
	baseURL := encoded["ANTHROPIC_BASE_URL"]
	if baseURL == "" {
		// Encode omits the normalized official endpoint. It was explicitly
		// supplied and validated above; restore it, never consult process env.
		baseURL = claudeaccount.DefaultAPIBaseURL
	}
	return &claudeProfileAuth{
		environment: []string{
			credential + "=" + encoded[credential],
			"ANTHROPIC_BASE_URL=" + baseURL,
			"CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST=1",
			"CLAUDE_CODE_DISABLE_ADVISOR_TOOL=1",
		},
		files: files, digest: sha256.Sum256(raw),
	}, nil
}

// Check the original bytes and identities, never reload replacement credentials.
// The caller checks before Dirty/bridge work and again immediately before exec.
func (a *claudeProfileAuth) check(home string) error {
	if a == nil {
		return errors.New("Claude profile authentication snapshot missing")
	}
	raw, current, err := readClaudeProfileAuth(home)
	if err != nil {
		return err
	}
	if !sameClaudeAuthDirectory(a.files.home, current.home) || !sameClaudeAuthDirectory(a.files.profile, current.profile) || !sameClaudeAuthSettings(a.files.settings, current.settings) || a.digest != sha256.Sum256(raw) {
		return errors.New("Claude profile authentication changed during controller lifetime")
	}
	return nil
}

// Read only the exact file through no-follow, directory-relative descriptors.
// Reject special/shared files and remote filesystems before reading any bytes.
// Every error is fixed text: filesystem or decoder errors may contain secrets.
func readClaudeProfileAuth(home string) (raw []byte, files claudeAuthFiles, retErr error) {
	if !filepath.IsAbs(home) || filepath.Clean(home) != home || strings.TrimSpace(home) != home {
		return nil, files, errors.New("invalid dedicated Claude profile path")
	}
	configDir := providerroot.ConfigDir("claude")
	if configDir == "" || configDir == "." || configDir == ".." || filepath.Base(configDir) != configDir {
		return nil, files, errors.New("invalid Claude configuration directory")
	}
	h, st, err := openClaudeAuthDirectory(unix.AT_FDCWD, home)
	if err != nil {
		return nil, files, err
	}
	defer func() {
		if h.Close() != nil {
			retErr = errors.New("Claude authentication home close failed")
		}
	}()
	files.home = st
	p, st, err := openClaudeAuthDirectory(int(h.Fd()), configDir)
	if err != nil {
		return nil, files, err
	}
	defer func() {
		if p.Close() != nil {
			retErr = errors.New("Claude authentication profile close failed")
		}
	}()
	files.profile = st
	fd, err := unix.Openat(int(p.Fd()), "settings.json", unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, files, errors.New("private Claude authentication settings unavailable")
	}
	f := os.NewFile(uintptr(fd), "claude-profile-auth")
	defer func() {
		if f.Close() != nil {
			retErr = errors.New("Claude authentication settings close failed")
		}
	}()
	if unix.Fstat(fd, &files.settings) != nil {
		return nil, files, errors.New("Claude authentication settings metadata unavailable")
	}
	s := files.settings
	if s.Mode&unix.S_IFMT != unix.S_IFREG || (s.Mode&07777 != 0600 && s.Mode&07777 != 0400) || s.Uid != uint32(os.Geteuid()) || s.Nlink != 1 || s.Size <= 0 || s.Size > claudeProfileAuthLimit {
		return nil, files, errors.New("unsafe or oversized Claude authentication settings")
	}
	raw, err = io.ReadAll(io.LimitReader(f, claudeProfileAuthLimit+1))
	if err != nil || int64(len(raw)) != s.Size || len(raw) > claudeProfileAuthLimit {
		return nil, files, errors.New("Claude authentication settings read failed")
	}
	var after, namedSettings, namedProfile, namedHome unix.Stat_t
	if unix.Fstat(fd, &after) != nil || unix.Fstatat(int(p.Fd()), "settings.json", &namedSettings, unix.AT_SYMLINK_NOFOLLOW) != nil || unix.Fstatat(int(h.Fd()), configDir, &namedProfile, unix.AT_SYMLINK_NOFOLLOW) != nil || unix.Lstat(home, &namedHome) != nil || !sameClaudeAuthSettings(s, after) || !sameClaudeAuthSettings(s, namedSettings) || !sameClaudeAuthDirectory(files.profile, namedProfile) || !sameClaudeAuthDirectory(files.home, namedHome) {
		return nil, files, errors.New("Claude authentication files changed while reading")
	}
	return raw, files, nil
}

func openClaudeAuthDirectory(parent int, name string) (*os.File, unix.Stat_t, error) {
	var st unix.Stat_t
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, st, errors.New("private Claude authentication directory unavailable")
	}
	f := os.NewFile(uintptr(fd), "claude-profile-auth-directory")
	var fs unix.Statfs_t
	if unix.Fstat(fd, &st) != nil || unix.Fstatfs(fd, &fs) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 || st.Mode&07000 != 0 || fs.Type == unix.FUSE_SUPER_MAGIC || fs.Type == unix.NFS_SUPER_MAGIC || fs.Type == unix.CIFS_SUPER_MAGIC || fs.Type == unix.SMB2_SUPER_MAGIC {
		_ = f.Close()
		return nil, st, errors.New("local private Claude authentication directory required")
	}
	return f, st, nil
}

func sameClaudeAuthDirectory(a, b unix.Stat_t) bool {
	// Directory timestamps may change when the vendor appends its own history.
	return a.Dev == b.Dev && a.Ino == b.Ino && a.Mode == b.Mode && a.Uid == b.Uid && a.Gid == b.Gid
}

func sameClaudeAuthSettings(a, b unix.Stat_t) bool {
	return sameClaudeAuthDirectory(a, b) && a.Nlink == b.Nlink && a.Size == b.Size && a.Mtim == b.Mtim && a.Ctim == b.Ctim
}

// Only {"env": {allowed string keys...}} is a native authentication projection.
// Reject duplicates, unknown fields, OAuth/cloud/helpers and non-string values;
// do not accept or pass through ordinary user settings even in restricted mode.
func decodeClaudeProfileAuth(raw []byte) (map[string]string, error) {
	invalid := errors.New("invalid or unsupported Claude authentication projection")
	if !utf8.Valid(raw) {
		return nil, invalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return nil, invalid
	}
	values := map[string]string{}
	t, err = d.Token()
	if err != nil || t != "env" {
		return nil, invalid
	}
	t, err = d.Token()
	if err != nil || t != json.Delim('{') {
		return nil, invalid
	}
	for d.More() {
		t, err = d.Token()
		key, ok := t.(string)
		if err != nil || !ok {
			return nil, invalid
		}
		switch key {
		case "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST", "CLAUDE_CODE_DISABLE_ADVISOR_TOOL":
		default:
			return nil, invalid
		}
		if _, duplicate := values[key]; duplicate {
			return nil, invalid
		}
		t, err = d.Token()
		value, ok := t.(string)
		if err != nil || !ok || value == "" || strings.TrimSpace(value) != value || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return nil, invalid
		}
		if (key == "CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST" || key == "CLAUDE_CODE_DISABLE_ADVISOR_TOOL") && value != "1" {
			return nil, invalid
		}
		values[key] = value
	}
	t, err = d.Token()
	if err != nil || t != json.Delim('}') {
		return nil, invalid
	}
	t, err = d.Token()
	if err != nil || t != json.Delim('}') {
		return nil, invalid
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, invalid
	}
	return values, nil
}
