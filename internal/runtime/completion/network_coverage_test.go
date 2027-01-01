package completion

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/transport/http/webuicontrolplaneapi"
)

func TestProxyNetworkFetchAndCache(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/management/proxy-candidates" || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("p", 64) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"candidates":[{"id":"hk1","name":"HK One","source":"sub","available":true,"country":"HK","cityCode":"HKG"}]}`))
	}))
	defer server.Close()

	home := t.TempDir()
	now := time.Unix(1700000000000, 0) // ms aligned
	env := Environment{
		Getenv: func(name string) string {
			switch name {
			case "AIH_SERVER_BASE_URL":
				return server.URL
			case "AIH_SERVER_MANAGEMENT_KEY":
				return strings.Repeat("p", 64)
			}
			return ""
		},
		Now: func() time.Time { return now },
	}
	choices := listProxyCandidates(env, home)
	joined := strings.Join(proxyChoiceValues(choices), ",")
	if !strings.Contains(joined, "auto") || !strings.Contains(joined, "id:") {
		t.Fatalf("代理候选=%s", joined)
	}
	if calls.Load() != 1 {
		t.Fatalf("首次应请求管理面，calls=%d", calls.Load())
	}
	again := listProxyCandidates(env, home)
	if len(again) != len(choices) || calls.Load() != 1 {
		t.Fatalf("1 秒内应命中本地缓存: calls=%d", calls.Load())
	}
	env.Now = func() time.Time { return now.Add(2 * time.Second) }
	_ = listProxyCandidates(env, home)
	if calls.Load() != 2 {
		t.Fatalf("缓存过期后应重新请求: calls=%d", calls.Load())
	}
	if got := listProxyCandidates(env, ""); got != nil {
		t.Fatalf("空 aiHome 应返回 nil: %+v", got)
	}

	// 失败路径统一返回空快照，不泄露错误。
	badStatus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer badStatus.Close()
	if snap := fetchProxySnapshot(proxyManagementConfig{baseURL: badStatus.URL, managementKey: "k"}); snap.OK || len(snap.Candidates) != 0 {
		t.Fatalf("非 200 应返回空快照: %+v", snap)
	}
	badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not-json"))
	}))
	defer badJSON.Close()
	if snap := fetchProxySnapshot(proxyManagementConfig{baseURL: badJSON.URL, managementKey: "k"}); snap.OK {
		t.Fatalf("非法 JSON 应返回空快照: %+v", snap)
	}
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/", http.StatusFound)
	}))
	defer redirect.Close()
	if snap := fetchProxySnapshot(proxyManagementConfig{baseURL: redirect.URL, managementKey: "k"}); snap.OK {
		t.Fatalf("重定向不应跟随: %+v", snap)
	}
	if snap := fetchProxySnapshot(proxyManagementConfig{baseURL: "http://127.0.0.1:1", managementKey: "k"}); snap.OK {
		t.Fatalf("不可达地址应返回空快照: %+v", snap)
	}

	writeProxySnapshotCache(home+"/nested/cache.json", []proxySnapshotCandidate{{ID: "hk1", Name: "HK", Available: true}}, now)
	if rows, ok := readProxySnapshotCache(home+"/nested/cache.json", now.Add(500*time.Millisecond)); !ok || len(rows) != 1 {
		t.Fatalf("手工写入缓存读取失败: ok=%v rows=%+v", ok, rows)
	}
}

func TestRemoteTargetNetworkCandidates(t *testing.T) {
	key := strings.Repeat("r", 64)
	remoteServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		payload := map[string]any{
			"ok":       true,
			"serverId": "srv-1",
			"inventory": map[string]any{
				"workspaces": []map[string]any{{"id": "ws1", "label": "Remote WS"}},
				"runners":    []map[string]any{{"id": "r1", "provider": "codex"}},
				"accounts":   []map[string]any{{"accountRef": "acct_aaaaaaaaaaaaaaaaaaaa", "provider": "codex"}},
				"models":     []map[string]any{{"accountRef": "acct_aaaaaaaaaaaaaaaaaaaa", "provider": "codex", "catalogModelId": "gpt-6", "cliModelName": "gpt-6-cli", "effective": true}},
			},
		}
		_ = json.NewEncoder(w).Encode(payload)
	}))
	defer remoteServer.Close()

	home := t.TempDir()
	saved, _, err := webuicontrolplaneapi.SaveProfile(context.Background(), home, map[string]any{
		"id": "p1", "name": "Mock", "endpoint": remoteServer.URL, "managementKey": key,
	}, map[string]any{"active": true})
	if err != nil {
		t.Fatalf("保存 profile 失败: %v", err)
	}
	if saved == nil {
		t.Fatal("保存 profile 返回空")
	}
	profiles := listRemoteTargetCandidates(home, remoteTargetRequest{Action: "profiles"})
	if len(profiles) == 0 || profiles[0].Value == "" {
		t.Fatalf("profiles 候选=%+v", profiles)
	}
	workspaces := listRemoteTargetCandidates(home, remoteTargetRequest{Field: "workspace"})
	if len(workspaces) != 1 || workspaces[0].Value != "ws1" {
		t.Fatalf("远程 workspace 候选=%+v", workspaces)
	}
	serverID := listRemoteTargetCandidates(home, remoteTargetRequest{Field: "server-id"})
	if len(serverID) != 1 || serverID[0].Value != "srv-1" {
		t.Fatalf("server-id 候选=%+v", serverID)
	}
	if got := listRemoteTargetCandidates(home, remoteTargetRequest{Field: "workspace", ServerID: "other"}); len(got) != 0 {
		t.Fatalf("serverID 不匹配应返回空: %+v", got)
	}
	models := listRemoteTargetCandidates(home, remoteTargetRequest{Field: "model"})
	if len(models) != 2 {
		t.Fatalf("远程 model 候选=%+v", models)
	}
	if got := listRemoteTargetCandidates(home, remoteTargetRequest{Field: "workspace", Server: "missing"}); len(got) != 0 {
		t.Fatalf("未知 profile 应返回空: %+v", got)
	}

	// 认证失败 / 非法响应都 fail-closed。
	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer unauthorized.Close()
	badHome := t.TempDir()
	if _, _, err := webuicontrolplaneapi.SaveProfile(context.Background(), badHome, map[string]any{
		"id": "bad", "name": "Bad", "endpoint": unauthorized.URL, "managementKey": key,
	}, map[string]any{"active": true}); err != nil {
		t.Fatalf("保存 bad profile: %v", err)
	}
	if got := listRemoteTargetCandidates(badHome, remoteTargetRequest{Field: "workspace"}); len(got) != 0 {
		t.Fatalf("401 应返回空: %+v", got)
	}
}

func TestWorkspaceConnectorNetworkCandidates(t *testing.T) {
	key := strings.Repeat("w", 64)
	connectorServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/management/webui/workspace-connectors" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		payload := map[string]any{
			"ok":    true,
			"count": 2,
			"workspaces": []map[string]any{
				{"id": "connws1", "label": "Conn WS", "state": "online", "rootLabel": "/work"},
				{"id": "connws2", "label": "Other", "state": "offline"},
			},
		}
		_ = json.NewEncoder(w).Encode(payload)
	}))
	defer connectorServer.Close()

	home := t.TempDir()
	if _, _, err := webuicontrolplaneapi.SaveProfile(context.Background(), home, map[string]any{
		"id": "wp1", "name": "Workspace Mock", "endpoint": connectorServer.URL, "managementKey": key,
	}, map[string]any{"active": true}); err != nil {
		t.Fatalf("保存 workspace profile: %v", err)
	}
	profiles := listWorkspaceCandidates(home, workspaceRequest{Action: "profiles"})
	if len(profiles) == 0 {
		t.Fatalf("workspace profiles=%+v", profiles)
	}
	workspaces := listWorkspaceCandidates(home, workspaceRequest{})
	if len(workspaces) != 2 || workspaces[0].Value != "connws1" || workspaces[0].Group != "工作区 Connector" {
		t.Fatalf("workspace 候选=%+v", workspaces)
	}
	filtered := listWorkspaceCandidates(home, workspaceRequest{Current: "connws2"})
	if len(filtered) != 1 || filtered[0].Value != "connws2" {
		t.Fatalf("workspace 过滤=%+v", filtered)
	}
	if got := listWorkspaceCandidates(home, workspaceRequest{Server: "missing"}); len(got) != 0 {
		t.Fatalf("未知 profile 应返回空: %+v", got)
	}
}

func TestSessionsUncachedScanPaths(t *testing.T) {
	home := t.TempDir()
	hostHome := t.TempDir()
	env := Environment{
		Getenv:      func(string) string { return "" },
		UserHomeDir: func() (string, error) { return hostHome, nil },
		Now:         func() time.Time { return time.Unix(1700000000, 0) },
	}
	if got := listProviderSessions(env, home, hostHome, "codex", "", "", 10); len(got) != 0 {
		t.Fatalf("空目录不应有会话: %+v", got)
	}
	if got := listResumeSessions(env, home, hostHome, ""); len(got) != 0 {
		t.Fatalf("空目录不应有恢复会话: %+v", got)
	}
}
