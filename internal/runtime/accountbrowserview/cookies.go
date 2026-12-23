package accountbrowserview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserhost"
	"github.com/madou1217/ai_home/internal/runtime/browsercookieimport"
)

const (
	devToolsActivePortFile = "DevToolsActivePort"
	importTimeout          = 2 * time.Minute
)

// publicImportError keeps browser/profile/keychain details off the wire.
func publicImportError(err error) string {
	switch {
	case errors.Is(err, browsercookieimport.ErrKeychainDenied):
		return "browser_cookie_keychain_denied"
	case errors.Is(err, browsercookieimport.ErrProfileNotFound):
		return "browser_cookie_profile_unavailable"
	case errors.Is(err, browsercookieimport.ErrProfileBusy):
		return "browser_cookie_source_busy"
	case errors.Is(err, browsercookieimport.ErrFilePermission):
		return "browser_cookie_import_permission_required"
	case errors.Is(err, browsercookieimport.ErrUnsupported):
		return "browser_cookie_import_platform_unavailable"
	default:
		return "browser_cookie_import_failed"
	}
}

// importCookiesIntoProfile restores cookies through the embedded browser's own
// DevTools endpoint. The browser encrypts and commits them itself, so the host
// never touches the target profile's key or database.
func importCookiesIntoProfile(ctx context.Context, profileDir string, options CookieImportOptions) (int, int, error) {
	cookies, stats, err := browsercookieimport.Read(ctx, options.Browser, options.Profile, options.Domain)
	if err != nil {
		return 0, stats.Skipped, err
	}
	if len(cookies) == 0 {
		return 0, stats.Skipped, nil
	}
	return setCookiesViaCDP(ctx, profileDir, cookies, stats.Skipped)
}

// setCookiesViaCDP writes decrypted cookies through the browser itself. The
// target profile never receives a raw database write from the host.
func setCookiesViaCDP(ctx context.Context, profileDir string, cookies []browsercookieimport.Cookie, initialSkipped int) (int, int, error) {
	ctx, cancel := context.WithTimeout(ctx, importTimeout)
	defer cancel()
	session, closeSession, err := openCDPPage(ctx, profileDir)
	if err != nil {
		return 0, initialSkipped, err
	}
	defer closeSession()
	if err := session.call(ctx, "Network.enable", nil); err != nil {
		return 0, initialSkipped, err
	}
	imported, skipped := 0, initialSkipped
	for _, cookie := range cookies {
		if strings.TrimSpace(cookie.Name) == "" {
			skipped++
			continue
		}
		params, ok := cookieCommandParams(cookie)
		if !ok {
			skipped++
			continue
		}
		result, err := session.callWithResult(ctx, "Network.setCookie", params)
		if err != nil {
			skipped++
			continue
		}
		var outcome struct {
			Success bool `json:"success"`
		}
		if json.Unmarshal(result, &outcome) != nil || !outcome.Success {
			skipped++
			continue
		}
		imported++
	}
	return imported, skipped, nil
}

// ImportCookiesFile imports a browser-provided Cookies database into a running
// profile. It exists for macOS hosts where App Data protection blocks the
// service from reading another browser's profile directly.
func (s *Service) ImportCookiesFile(ctx context.Context, profileDir, databasePath, browserID, domain, openURL string) (int, int, error) {
	if !filepath.IsAbs(profileDir) || !filepath.IsAbs(databasePath) {
		return 0, 0, surfaceFailure("browser_storage_unavailable")
	}
	if _, loaded := s.importing.LoadOrStore(profileDir, struct{}{}); loaded {
		return 0, 0, ErrImportBusy
	}
	defer s.importing.Delete(profileDir)
	ctx, cancel := context.WithTimeout(ctx, importTimeout)
	defer cancel()
	cookies, stats, err := browsercookieimport.ReadFile(ctx, browserID, databasePath, domain)
	if err != nil {
		return 0, stats.Skipped, err
	}
	imported, skipped, err := setCookiesViaCDP(ctx, accountbrowserhost.UserDataDir(profileDir), cookies, stats.Skipped)
	if err != nil {
		return imported, skipped, err
	}
	if openURL != "" {
		if navErr := navigateRunningBrowser(ctx, accountbrowserhost.UserDataDir(profileDir), openURL); navErr != nil {
			return imported, skipped, navErr
		}
	}
	return imported, skipped, nil
}

// importIntoRunning restores cookies into an already running session and can
// open one page from the source browser in the same step.
func (s *Service) importIntoRunning(profileDir string, t Transport, command Command) {
	if _, loaded := s.importing.LoadOrStore(profileDir, struct{}{}); loaded {
		_ = t.Send(context.Background(), Event{Type: "import_error", Error: "browser_import_busy"})
		return
	}
	defer s.importing.Delete(profileDir)
	ctx, cancel := context.WithTimeout(context.Background(), importTimeout)
	defer cancel()
	dataDir := accountbrowserhost.UserDataDir(profileDir)
	imported, skipped, importErr := importCookiesIntoProfile(ctx, dataDir, CookieImportOptions{
		Browser: command.ImportBrowser,
		Profile: command.ImportProfile,
		Domain:  command.ImportDomain,
	})
	if importErr != nil {
		_ = t.Send(ctx, Event{Type: "import_error", Error: publicImportError(importErr)})
		return
	}
	if command.URL != "" {
		if navErr := navigateRunningBrowser(ctx, dataDir, command.URL); navErr != nil {
			_ = t.Send(ctx, Event{Type: "import_error", Error: "browser_import_navigation_failed"})
			return
		}
	}
	_ = t.Send(ctx, Event{Type: "imported", Imported: imported, Skipped: skipped})
}

// navigateRunningBrowser uses the same DevTools page as the cookie import, so
// an imported session can continue on the page the user selected.
func navigateRunningBrowser(ctx context.Context, profileDir, targetURL string) error {
	if _, err := validateNavigateURL(targetURL); err != nil {
		return err
	}
	session, closeSession, err := openCDPPage(ctx, profileDir)
	if err != nil {
		return err
	}
	defer closeSession()
	if err := session.call(ctx, "Page.enable", nil); err != nil {
		return err
	}
	_, err = session.callWithResult(ctx, "Page.navigate", map[string]any{"url": targetURL})
	return err
}

// openCDPPage connects to the page target inside the private profile. It never
// scans ports: the browser writes its loopback endpoint into DevToolsActivePort.
func openCDPPage(ctx context.Context, profileDir string) (*cdpSession, func(), error) {
	port, err := waitDevToolsPort(ctx, profileDir)
	if err != nil {
		return nil, nil, err
	}
	target, err := firstPageTarget(ctx, port)
	if err != nil {
		return nil, nil, err
	}
	return dialCDP(ctx, target)
}

// dialCDP connects to an explicit DevTools target. Callers that create the page
// target themselves use this so no discovery race can pick another target.
func dialCDP(ctx context.Context, target string) (*cdpSession, func(), error) {
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	conn, _, err := websocket.Dial(ctx, target, &websocket.DialOptions{
		HTTPClient:      client,
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return nil, nil, errors.New("devtools connection failed")
	}
	conn.SetReadLimit(8 * 1024 * 1024)
	return &cdpSession{conn: conn}, func() { conn.CloseNow() }, nil
}

// waitDevToolsPort reads the loopback port the browser wrote into its private
// profile after start. It never scans ports or reads another process's files.
func waitDevToolsPort(ctx context.Context, profileDir string) (int, error) {
	path := filepath.Join(profileDir, devToolsActivePortFile)
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			line := strings.SplitN(strings.TrimSpace(string(raw)), "\n", 2)[0]
			if port, parseErr := strconv.Atoi(strings.TrimSpace(line)); parseErr == nil && port > 0 && port < 65536 {
				return port, nil
			}
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return 0, errors.New("devtools endpoint did not start")
}

func firstPageTarget(ctx context.Context, port int) (string, error) {
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 2 * time.Second}
	url := fmt.Sprintf("http://127.0.0.1:%d/json/list", port)
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err == nil {
			response, requestErr := client.Do(request)
			if requestErr == nil {
				var targets []struct {
					Type                 string `json:"type"`
					URL                  string `json:"url"`
					WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
				}
				decodeErr := json.NewDecoder(response.Body).Decode(&targets)
				_ = response.Body.Close()
				if decodeErr == nil {
					var fallback string
					for _, target := range targets {
						if target.Type != "page" || target.WebSocketDebuggerURL == "" {
							continue
						}
						if target.URL == "about:blank" {
							return target.WebSocketDebuggerURL, nil
						}
						if fallback == "" {
							fallback = target.WebSocketDebuggerURL
						}
					}
					if fallback != "" {
						return fallback, nil
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return "", errors.New("no page target available")
}

func cookieCommandParams(cookie browsercookieimport.Cookie) (map[string]any, bool) {
	path := strings.TrimSpace(cookie.Path)
	if path == "" {
		path = "/"
	}
	params := map[string]any{
		"name":     cookie.Name,
		"value":    cookie.Value,
		"path":     path,
		"secure":   cookie.Secure,
		"httpOnly": cookie.HTTPOnly,
	}
	host := strings.TrimSpace(cookie.Domain)
	if host == "" {
		return nil, false
	}
	if strings.HasPrefix(host, ".") {
		params["domain"] = strings.TrimPrefix(host, ".")
	} else {
		scheme := "http"
		if cookie.Secure {
			scheme = "https"
		}
		params["url"] = scheme + "://" + host + "/"
	}
	if cookie.ExpiresSec > 0 {
		params["expires"] = cookie.ExpiresSec
	}
	switch cookie.SameSite {
	case 1:
		params["sameSite"] = "None"
	case 2:
		params["sameSite"] = "Lax"
	case 3:
		params["sameSite"] = "Strict"
	}
	return params, true
}

type cdpSession struct {
	conn *websocket.Conn
	id   int64
}

func (s *cdpSession) call(ctx context.Context, method string, params any) error {
	_, err := s.callWithResult(ctx, method, params)
	return err
}

func (s *cdpSession) callWithResult(ctx context.Context, method string, params any) (json.RawMessage, error) {
	s.id++
	request := map[string]any{"id": s.id, "method": method}
	if params != nil {
		request["params"] = params
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	if err := s.conn.Write(ctx, websocket.MessageText, raw); err != nil {
		return nil, err
	}
	for {
		_, message, err := s.conn.Read(ctx)
		if err != nil {
			return nil, err
		}
		var envelope struct {
			ID     int64           `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if json.Unmarshal(message, &envelope) != nil || envelope.ID != s.id {
			continue
		}
		if len(envelope.Error) > 0 && string(envelope.Error) != "null" {
			return nil, errors.New("devtools command rejected")
		}
		return envelope.Result, nil
	}
}

// PublicImportErrorCode exposes only the closed import error vocabulary so the
// transport can return a stable code without leaking keychain or path details.
func PublicImportErrorCode(err error) string { return publicImportError(err) }

// ImportTabCookies reads the selected source browser's profiles through the
// user's Terminal (macOS App Data protection blocks launchd), merges cookies
// for the requested site and injects them into the running profile. This is
// the tab-driven path: choose a page, get that site's login.
func (s *Service) ImportTabCookies(ctx context.Context, profileDir, browserID, domain, openURL string) (int, int, error) {
	if !filepath.IsAbs(profileDir) {
		return 0, 0, surfaceFailure("browser_storage_unavailable")
	}
	if _, loaded := s.importing.LoadOrStore(profileDir, struct{}{}); loaded {
		return 0, 0, ErrImportBusy
	}
	defer s.importing.Delete(profileDir)
	ctx, cancel := context.WithTimeout(ctx, importTimeout)
	defer cancel()
	paths, cleanup, err := browsercookieimport.CopyProfilesViaTerminal(ctx, browserID)
	if err != nil {
		return 0, 0, err
	}
	defer cleanup()
	merged := make(map[string]browsercookieimport.Cookie)
	skipped := 0
	for _, path := range paths {
		cookies, stats, readErr := browsercookieimport.ReadFile(ctx, browserID, path, domain)
		skipped += stats.Skipped
		if readErr != nil {
			continue
		}
		for _, cookie := range cookies {
			merged[cookie.Domain+"\x1f"+cookie.Name+"\x1f"+cookie.Path] = cookie
		}
	}
	list := make([]browsercookieimport.Cookie, 0, len(merged))
	for _, cookie := range merged {
		list = append(list, cookie)
	}
	if len(list) == 0 {
		return 0, skipped, nil
	}
	imported, setSkipped, setErr := setCookiesViaCDP(ctx, accountbrowserhost.UserDataDir(profileDir), list, skipped)
	if setErr != nil {
		return imported, setSkipped, setErr
	}
	if openURL != "" {
		if navErr := navigateRunningBrowser(ctx, accountbrowserhost.UserDataDir(profileDir), openURL); navErr != nil {
			return imported, setSkipped, navErr
		}
	}
	return imported, setSkipped, nil
}
