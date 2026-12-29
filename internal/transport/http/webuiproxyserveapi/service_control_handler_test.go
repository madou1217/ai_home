package webuiproxyserveapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/madou1217/ai_home/internal/runtime/proxyserve"
)

type stubSessionManager struct{}

func (stubSessionManager) View() proxyserve.View { return proxyserve.View{} }
func (stubSessionManager) Start(_ context.Context, _ proxyserve.Request) (proxyserve.View, error) {
	return proxyserve.View{}, nil
}
func (stubSessionManager) Stop(_ context.Context) error { return nil }

type allowAuthorizer struct{}

func (allowAuthorizer) Authorized(*http.Request) bool { return true }

type fakeServiceManager struct {
	lastAction  string
	lastContent string
	lastApply   bool
	lastInstall proxyserve.ServiceRequest
	failControl bool
}

func (f *fakeServiceManager) ServiceStatus(_ context.Context) (proxyserve.ServiceView, error) {
	return proxyserve.ServiceView{Installed: true, Running: true, Platform: "darwin", Backend: "launchd", UnitKind: "plist", AutoStartEnabled: true, HTTPPort: 16152, SocksPort: 16153}, nil
}
func (f *fakeServiceManager) InstallService(_ context.Context, req proxyserve.ServiceRequest) (proxyserve.ServiceView, error) {
	f.lastInstall = req
	return f.ServiceStatus(context.Background())
}
func (f *fakeServiceManager) UninstallService(_ context.Context) (proxyserve.ServiceView, error) {
	return proxyserve.ServiceView{}, nil
}
func (f *fakeServiceManager) ControlService(_ context.Context, action string) (proxyserve.ServiceView, error) {
	f.lastAction = action
	if f.failControl {
		return proxyserve.ServiceView{}, proxyserve.ErrInvalidServiceAction
	}
	return f.ServiceStatus(context.Background())
}
func (f *fakeServiceManager) ServiceUnit(_ context.Context) (proxyserve.UnitView, error) {
	return proxyserve.UnitView{Platform: "darwin", Format: "xml-plist", Content: "<plist/>", Exists: true}, nil
}
func (f *fakeServiceManager) ServiceUnitDefault(_ context.Context) (proxyserve.UnitView, error) {
	return proxyserve.UnitView{Platform: "linux", Format: "ini", Content: "[Service]", Editable: true}, nil
}
func (f *fakeServiceManager) SaveServiceUnit(_ context.Context, content string, apply bool) (proxyserve.ServiceView, error) {
	f.lastContent = content
	f.lastApply = apply
	if content == "BAD" {
		return proxyserve.ServiceView{}, proxyserve.ErrInvalidUnitContent
	}
	return f.ServiceStatus(context.Background())
}

func TestProxyServiceControlAndUnitHTTPContract(t *testing.T) {
	svc := &fakeServiceManager{}
	h, err := NewHandler(Dependencies{Authorizer: allowAuthorizer{}, Manager: stubSessionManager{}, Service: svc})
	if err != nil {
		t.Fatal(err)
	}

	do := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			raw, _ := json.Marshal(body)
			buf.Write(raw)
		}
		req := httptest.NewRequest(method, path, &buf)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	t.Run("status includes platform and autostart", func(t *testing.T) {
		rec := do(http.MethodGet, ServicePath, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Service proxyserve.ServiceView `json:"service"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Service.Platform != "darwin" || resp.Service.Backend != "launchd" || !resp.Service.AutoStartEnabled || resp.Service.HTTPPort != 16152 {
			t.Fatalf("unexpected service view: %+v", resp.Service)
		}
	})

	t.Run("control lifecycle actions whitelisted", func(t *testing.T) {
		for _, action := range []string{"start", "stop", "restart", "enable", "disable"} {
			rec := do(http.MethodPost, ServiceControlPath, map[string]any{"action": action})
			if rec.Code != http.StatusOK || svc.lastAction != action {
				t.Fatalf("action %s code=%d lastAction=%s body=%s", action, rec.Code, svc.lastAction, rec.Body.String())
			}
		}
		if rec := do(http.MethodPost, ServiceControlPath, map[string]any{"action": "uninstall"}); rec.Code != http.StatusBadRequest {
			t.Fatalf("uninstall must not be allowed on lifecycle endpoint: code=%d", rec.Code)
		}
		if rec := do(http.MethodPost, ServiceControlPath, map[string]any{"action": "start", "extra": 1}); rec.Code != http.StatusBadRequest {
			t.Fatalf("unknown fields must be rejected: code=%d", rec.Code)
		}
	})

	t.Run("unit read default and save", func(t *testing.T) {
		if rec := do(http.MethodGet, ServiceUnitPath, nil); rec.Code != http.StatusOK {
			t.Fatalf("unit read code=%d", rec.Code)
		}
		if rec := do(http.MethodGet, ServiceUnitDefaultPath, nil); rec.Code != http.StatusOK {
			t.Fatalf("unit default code=%d", rec.Code)
		}
		if rec := do(http.MethodPost, ServiceUnitSavePath, map[string]any{"content": "<plist>ok</plist>", "apply": true}); rec.Code != http.StatusOK {
			t.Fatalf("valid save failed code=%d body=%s", rec.Code, rec.Body.String())
		}
		if !svc.lastApply || svc.lastContent != "<plist>ok</plist>" {
			t.Fatalf("save args not forwarded: %+v", svc)
		}
		if rec := do(http.MethodPost, ServiceUnitSavePath, map[string]any{"content": "BAD", "apply": false}); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid unit content must return 400, got %d", rec.Code)
		}
	})

	t.Run("install forwards ports", func(t *testing.T) {
		rec := do(http.MethodPost, ServiceInstallPath, map[string]any{"selector": "auto", "httpPort": 16152, "socksPort": 16153})
		if rec.Code != http.StatusOK || svc.lastInstall.HTTPPort != 16152 || svc.lastInstall.SocksPort != 16153 {
			t.Fatalf("install ports not forwarded: code=%d req=%+v body=%s", rec.Code, svc.lastInstall, rec.Body.String())
		}
	})
}
