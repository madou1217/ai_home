package accountbrowserview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const (
	cookieSnapshotName    = ".cookie-snapshot.json"
	cookieSnapshotMaxSize = 16 << 20
	cookieSnapshotPeriod  = 20 * time.Second
)

// Cookie snapshots are needed where Chromium uses an in-memory mock keychain:
// without a persistent Keychain-encrypted Safe Storage key, Chromium cannot
// re-decrypt its SQLite cookie store on the next launch. Snapshots hold the
// cookie jar server-side in the private profile directory and are never exposed
// through HTTP.
func cookieSnapshotEnabled() bool { return runtime.GOOS == "darwin" }

func cookieSnapshotPath(dir string) string {
	if !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Join(dir, cookieSnapshotName)
}

type cookieJarPayload struct {
	Cookies *[]json.RawMessage `json:"cookies"`
}

func writeCookieSnapshotPayload(dir string, raw []byte) error {
	if len(raw) == 0 || len(raw) > cookieSnapshotMaxSize {
		return nil
	}
	var payload cookieJarPayload
	if json.Unmarshal(raw, &payload) != nil || payload.Cookies == nil {
		return errors.New("cookie snapshot payload invalid")
	}
	clean, err := json.Marshal(cookieJarPayload{Cookies: payload.Cookies})
	if err != nil {
		return err
	}
	path := cookieSnapshotPath(dir)
	if path == "" {
		return nil
	}
	if prev, readErr := os.ReadFile(path); readErr == nil && bytes.Equal(prev, clean) {
		return nil
	}
	tmp, err := os.CreateTemp(dir, ".cookie-snapshot-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err = tmp.Write(clean); err == nil {
		err = tmp.Chmod(0o600)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(name)
		return err
	}
	if err = os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

func saveCookieSnapshotViaSession(ctx context.Context, session *cdpSession, dir string) error {
	if dir == "" {
		return nil
	}
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := session.call(callCtx, "Network.enable", nil); err != nil {
		return err
	}
	raw, err := session.callWithResult(callCtx, "Network.getAllCookies", nil)
	if err != nil {
		return err
	}
	return writeCookieSnapshotPayload(dir, raw)
}

func saveCookieSnapshotViaClient(ctx context.Context, client *cdpClient, dir string) error {
	if dir == "" {
		return nil
	}
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := client.call(callCtx, "Network.getAllCookies", nil)
	if err != nil {
		return err
	}
	return writeCookieSnapshotPayload(dir, raw)
}

func saveCookieSnapshot(ctx context.Context, pageTargetURL, dir string) error {
	if pageTargetURL == "" || dir == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	session, closeSession, err := dialCDP(ctx, pageTargetURL)
	if err != nil {
		return err
	}
	defer closeSession()
	return saveCookieSnapshotViaSession(ctx, session, dir)
}

func validSameSite(raw any) (string, bool) {
	s, ok := raw.(string)
	if !ok {
		return "", false
	}
	switch s {
	case "Strict", "Lax", "None":
		return s, true
	}
	return "", false
}

func restoreCookieSnapshotBestEffort(ctx context.Context, pageTargetURL, dir string) error {
	_, err := restoreCookieSnapshot(ctx, pageTargetURL, dir)
	return err
}

func restoreCookieSnapshot(ctx context.Context, pageTargetURL, dir string) (int, error) {
	if pageTargetURL == "" || dir == "" {
		return 0, nil
	}
	path := cookieSnapshotPath(dir)
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > cookieSnapshotMaxSize {
		return 0, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	var payload cookieJarPayload
	if json.Unmarshal(raw, &payload) != nil || payload.Cookies == nil {
		return 0, errors.New("cookie snapshot unreadable")
	}
	items := make([]map[string]any, 0, len(*payload.Cookies))
	for _, itemRaw := range *payload.Cookies {
		var item map[string]any
		if json.Unmarshal(itemRaw, &item) != nil {
			continue
		}
		name, _ := item["name"].(string)
		domain, _ := item["domain"].(string)
		value, _ := item["value"].(string)
		if name == "" || domain == "" || len(value) > 8192 {
			continue
		}
		p := map[string]any{
			"name":   name,
			"value":  value,
			"domain": domain,
		}
		if v, ok := item["path"].(string); ok && v != "" {
			p["path"] = v
		}
		if v, ok := item["secure"].(bool); ok {
			p["secure"] = v
		}
		if v, ok := item["httpOnly"].(bool); ok {
			p["httpOnly"] = v
		}
		if ss, ok := validSameSite(item["sameSite"]); ok {
			p["sameSite"] = ss
		}
		if exp, ok := item["expires"].(float64); ok && exp > 0 {
			p["expires"] = exp
		}
		items = append(items, p)
	}
	if len(items) == 0 {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	session, closeSession, err := dialCDP(ctx, pageTargetURL)
	if err != nil {
		return 0, err
	}
	defer closeSession()
	if err := session.call(ctx, "Network.enable", nil); err != nil {
		return 0, err
	}
	if _, err := session.callWithResult(ctx, "Network.setCookies", map[string]any{"cookies": items}); err != nil {
		return 0, err
	}
	return len(items), nil
}
