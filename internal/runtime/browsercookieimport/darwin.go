//go:build darwin

package browsercookieimport

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	"golang.org/x/crypto/pbkdf2"
	_ "modernc.org/sqlite"
)

type chromiumBrowser struct {
	ID       string
	Label    string
	BaseDir  string
	Service  string
	Profiles string // "Local State" lives in BaseDir.
}

var chromiumBrowsers = []chromiumBrowser{
	{
		ID:      "edge",
		Label:   "Microsoft Edge",
		BaseDir: "Library/Application Support/Microsoft Edge",
		Service: "Microsoft Edge Safe Storage",
	},
	{
		ID:      "chrome",
		Label:   "Google Chrome",
		BaseDir: "Library/Application Support/Google/Chrome",
		Service: "Chrome Safe Storage",
	},
}

const (
	maxCookieDatabaseBytes = 256 * 1024 * 1024
	maxSafeStorageBytes    = 4 * 1024
)

func sources() ([]Source, bool, string) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, false, "browser_cookie_home_unavailable"
	}
	result := make([]Source, 0, len(chromiumBrowsers))
	permissionDenied := false
	for _, browser := range chromiumBrowsers {
		base := filepath.Join(home, browser.BaseDir)
		if _, err := os.Stat(base); err != nil {
			if errors.Is(err, os.ErrPermission) {
				permissionDenied = true
			}
			continue
		}
		profiles, readErr := browserProfiles(base)
		if readErr != nil {
			if errors.Is(readErr, os.ErrPermission) {
				permissionDenied = true
			}
			continue
		}
		if len(profiles) == 0 {
			continue
		}
		result = append(result, Source{ID: browser.ID, Label: browser.Label, Profiles: profiles})
	}
	if len(result) == 0 {
		if permissionDenied {
			// macOS App Data protection blocks launchd services from enumerating
			// another app's Application Support directory.
			return nil, true, "browser_cookie_import_permission_required"
		}
		return nil, true, "browser_cookie_profiles_unavailable"
	}
	if permissionDenied {
		return result, true, "browser_cookie_import_permission_required"
	}
	return result, true, ""
}

// browserProfiles never trusts directory names without checking that a cookie
// database exists; the UI cannot select a profile this host cannot read.
func browserProfiles(base string) ([]Profile, error) {
	profiles := make([]Profile, 0, 8)
	names := map[string]string{}
	raw, err := os.ReadFile(filepath.Join(base, "Local State"))
	if err == nil {
		var state struct {
			Profile struct {
				InfoCache map[string]struct {
					Name string `json:"name"`
				} `json:"info_cache"`
			} `json:"profile"`
		}
		if json.Unmarshal(raw, &state) == nil {
			for id, meta := range state.Profile.InfoCache {
				names[id] = strings.TrimSpace(meta.Name)
			}
		}
	} else if errors.Is(err, os.ErrPermission) {
		return nil, err
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		if id == "System Profile" || id == "Guest Profile" || strings.HasPrefix(id, "Crashpad") {
			continue
		}
		path, ok := cookieDatabasePath(base, id)
		if !ok {
			continue
		}
		name := names[id]
		if name == "" {
			name = id
		}
		profiles = append(profiles, Profile{ID: id, Name: name, HasCookies: fileExists(path)})
	}
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].Name < profiles[j].Name })
	return profiles, nil
}

func cookieDatabasePath(base, profileID string) (string, bool) {
	for _, candidate := range []string{
		filepath.Join(base, profileID, "Network", "Cookies"),
		filepath.Join(base, profileID, "Cookies"),
	} {
		if fileExists(candidate) {
			return candidate, true
		}
	}
	return filepath.Join(base, profileID, "Cookies"), false
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func browserByID(id string) (chromiumBrowser, bool) {
	normalized := strings.ToLower(strings.TrimSpace(id))
	for _, browser := range chromiumBrowsers {
		if browser.ID == normalized {
			return browser, true
		}
	}
	return chromiumBrowser{}, false
}

func read(ctx context.Context, browserID, profileID, domain string) ([]Cookie, Stats, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, Stats{}, ErrUnsupported
	}
	browser, ok := browserByID(browserID)
	if !ok {
		return nil, Stats{}, ErrProfileNotFound
	}
	if !validProfileID(profileID) {
		return nil, Stats{}, ErrProfileNotFound
	}
	base := filepath.Join(home, browser.BaseDir)
	sourcePath, ok := cookieDatabasePath(base, profileID)
	if !ok {
		// A brand-new profile directory may exist without cookies yet.
		if _, statErr := os.Stat(filepath.Join(base, profileID)); statErr != nil {
			return nil, Stats{}, ErrProfileNotFound
		}
		return nil, Stats{}, nil
	}
	return readDatabase(ctx, browser, sourcePath, domain)
}

// readDatabase decrypts an explicit Cookies file. It exists so the WebUI can
// upload a user-selected database when macOS App Data protection blocks the
// service from reading another app's profile directly.
func readDatabase(ctx context.Context, browser chromiumBrowser, sourcePath, domain string) ([]Cookie, Stats, error) {
	copyDir, err := os.MkdirTemp("", "aih-cookie-import-")
	if err != nil {
		return nil, Stats{}, ErrProfileBusy
	}
	defer os.RemoveAll(copyDir)
	copied, err := copyCookieDatabase(sourcePath, copyDir)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return nil, Stats{}, ErrFilePermission
		}
		return nil, Stats{}, ErrProfileBusy
	}
	rows, stats, err := readRows(ctx, copied)
	if err != nil {
		return nil, stats, err
	}
	needsKey := false
	for _, row := range rows {
		if row.plainValue == "" {
			needsKey = true
			break
		}
	}
	var key []byte
	if needsKey {
		password, err := safeStoragePassword(ctx, browser.Service)
		if err != nil {
			return nil, stats, err
		}
		key = deriveSafeStorageKey(password)
	}
	domain = normalizeDomain(domain)
	cookies := make([]Cookie, 0, len(rows))
	for _, row := range rows {
		if domain != "" && !cookieMatchesDomain(row.hostKey, domain) {
			continue
		}
		if row.partitioned {
			stats.Skipped++
			continue
		}
		value := row.plainValue
		if value == "" {
			value, err = decryptValue(row.encrypted, key, row.hostKey)
			if err != nil {
				stats.Skipped++
				continue
			}
		}
		if strings.ContainsRune(value, 0) || strings.ContainsAny(row.hostKey, "\r\n\x00") {
			stats.Skipped++
			continue
		}
		expires := 0.0
		if row.hasExpires != 0 && row.expiresUTC > 0 {
			expires = float64(row.expiresUTC)/1e6 - 11644473600
			if expires <= float64(time.Now().Unix()) {
				stats.Skipped++
				continue
			}
		}
		cookies = append(cookies, Cookie{
			Name:       row.name,
			Value:      value,
			Domain:     row.hostKey,
			Path:       row.path,
			Secure:     row.secure != 0,
			HTTPOnly:   row.httpOnly != 0,
			SameSite:   int(row.sameSite),
			ExpiresSec: expires,
		})
	}
	return cookies, stats, nil
}

// readFile wraps an explicit database path with the same identity and size
// checks as a profile-owned database.
func readFile(ctx context.Context, browserID, databasePath, domain string) ([]Cookie, Stats, error) {
	browser, ok := browserByID(browserID)
	if !ok {
		return nil, Stats{}, ErrProfileNotFound
	}
	info, err := os.Stat(databasePath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxCookieDatabaseBytes {
		return nil, Stats{}, ErrProfileBusy
	}
	return readDatabase(ctx, browser, databasePath, domain)
}

func normalizeDomain(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	value = strings.TrimPrefix(value, ".")
	for _, r := range value {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' && r != '-' {
			return ""
		}
	}
	if len(value) > 253 || !strings.Contains(value, ".") {
		return ""
	}
	return value
}

func cookieMatchesDomain(hostKey, domain string) bool {
	host := strings.ToLower(strings.TrimPrefix(hostKey, "."))
	return host == domain || strings.HasSuffix(host, "."+domain)
}

func validProfileID(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 64 || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != ' ' && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

type cookieRow struct {
	hostKey     string
	name        string
	plainValue  string
	encrypted   []byte
	path        string
	expiresUTC  int64
	secure      int64
	httpOnly    int64
	sameSite    int64
	hasExpires  int64
	partitioned bool
}

func readRows(ctx context.Context, path string) ([]cookieRow, Stats, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return nil, Stats{}, ErrProfileBusy
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		return nil, Stats{}, ErrProfileBusy
	}
	hasPartition, err := hasColumn(ctx, db, "cookies", "top_frame_site_key")
	if err != nil {
		return nil, Stats{}, err
	}
	query := `SELECT host_key, name, value, encrypted_value, path, expires_utc, is_secure, is_httponly, samesite, has_expires`
	if hasPartition {
		query += `, top_frame_site_key`
	}
	query += ` FROM cookies`
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, Stats{}, ErrProfileBusy
	}
	defer rows.Close()
	result := make([]cookieRow, 0, 256)
	stats := Stats{}
	for rows.Next() {
		row := cookieRow{}
		var plain string
		var partition string
		dest := []any{&row.hostKey, &row.name, &plain, &row.encrypted, &row.path, &row.expiresUTC, &row.secure, &row.httpOnly, &row.sameSite, &row.hasExpires}
		if hasPartition {
			dest = append(dest, &partition)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, stats, ErrProfileBusy
		}
		stats.Read++
		row.plainValue = plain
		row.partitioned = strings.TrimSpace(partition) != ""
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, stats, ErrProfileBusy
	}
	return result, stats, nil
}

func hasColumn(ctx context.Context, db *sql.DB, table, column string) (bool, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return false, ErrProfileBusy
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, kind string
		var notNull, pk int
		var def any
		if err := rows.Scan(&cid, &name, &kind, &notNull, &def, &pk); err != nil {
			return false, ErrProfileBusy
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// copyCookieDatabase copies the database and its WAL files so a concurrently
// running source browser cannot change the rows while they are read.
func copyCookieDatabase(source, dir string) (string, error) {
	info, err := os.Stat(source)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return "", os.ErrPermission
		}
		return "", ErrProfileBusy
	}
	if !info.Mode().IsRegular() || info.Size() > maxCookieDatabaseBytes {
		return "", ErrProfileBusy
	}
	target := filepath.Join(dir, "Cookies")
	if err := copyFile(source, target); err != nil {
		return "", err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(source + suffix); err == nil {
			_ = copyFile(source+suffix, target+suffix)
		}
	}
	return target, nil
}

func copyFile(source, target string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func safeStoragePassword(ctx context.Context, service string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-w", "-s", service)
	var output bytes.Buffer
	command.Stdout = &limitedWriter{buffer: &output, remaining: maxSafeStorageBytes}
	command.Stderr = io.Discard
	if err := command.Run(); err != nil || output.Len() == 0 {
		return "", ErrKeychainDenied
	}
	return strings.TrimRight(output.String(), "\r\n"), nil
}

type limitedWriter struct {
	buffer    *bytes.Buffer
	remaining int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.remaining <= 0 {
		return len(p), nil
	}
	chunk := p
	if len(chunk) > w.remaining {
		chunk = chunk[:w.remaining]
	}
	w.remaining -= len(chunk)
	_, _ = w.buffer.Write(chunk)
	return len(p), nil
}

func deriveSafeStorageKey(password string) []byte {
	return pbkdf2.Key([]byte(password), []byte("saltysalt"), 1003, 16, sha1.New)
}

var errDecrypt = errors.New("cookie value could not be decrypted")

func decryptValue(encrypted, key []byte, hostKey string) (string, error) {
	if len(encrypted) < 3 {
		return "", errDecrypt
	}
	switch string(encrypted[:3]) {
	case "v10", "v11":
	default:
		// v20 app-bound values are intentionally unsupported.
		return "", errDecrypt
	}
	body := encrypted[3:]
	if len(body) == 0 || len(body)%aes.BlockSize != 0 {
		return "", errDecrypt
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", errDecrypt
	}
	plain := make([]byte, len(body))
	cipher.NewCBCDecrypter(block, bytes.Repeat([]byte{' '}, aes.BlockSize)).CryptBlocks(plain, body)
	plain, ok := unpadPKCS7(plain)
	if !ok {
		return "", errDecrypt
	}
	// Recent Chromium prepends SHA256(host_key) to defend against cookie
	// injection; strip it only when it matches this row's host.
	if len(plain) >= sha256.Size {
		digest := sha256.Sum256([]byte(hostKey))
		if bytes.Equal(plain[:sha256.Size], digest[:]) {
			plain = plain[sha256.Size:]
		}
	}
	if len(plain) == 0 {
		return "", nil
	}
	return string(plain), nil
}

func unpadPKCS7(value []byte) ([]byte, bool) {
	if len(value) == 0 || len(value)%aes.BlockSize != 0 {
		return nil, false
	}
	padding := int(value[len(value)-1])
	if padding < 1 || padding > aes.BlockSize || padding > len(value) {
		return nil, false
	}
	for _, b := range value[len(value)-padding:] {
		if int(b) != padding {
			return nil, false
		}
	}
	return value[:len(value)-padding], true
}
