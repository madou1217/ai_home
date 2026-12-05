package apps

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/outboundproxy"
)

func TestSourceRegistryClientWithServerTransport(t *testing.T) {
	old := http.DefaultTransport
	manager := outboundproxy.NewManager()
	http.DefaultTransport = manager
	t.Cleanup(func() { http.DefaultTransport = old })
	opts := Options{Platform: "linux"}
	client, err := sourceRegistryClient(opts, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	direct, ok := client.Transport.(*http.Transport)
	if !ok || direct.Proxy != nil {
		t.Fatal("empty service pool must preserve direct egress")
	}

	if err := manager.Update("http://127.0.0.1:8081"); err != nil {
		t.Fatal(err)
	}
	client, err = sourceRegistryClient(opts, time.Second)
	if err != nil || client.Transport != manager {
		t.Fatalf("configured service pool must handle registry requests: %v", err)
	}

	taskProxy := "http://127.0.0.1:8082"
	opts.Env = map[string]string{"HTTPS_PROXY": taskProxy, "NO_PROXY": "localhost"}
	client, err = sourceRegistryClient(opts, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok || transport.Proxy == nil {
		t.Fatal("task override requires its own proxy transport")
	}
	req, _ := http.NewRequest(http.MethodGet, "https://registry.npmjs.org/npm", nil)
	proxy, err := transport.Proxy(req)
	if err != nil || proxy == nil || proxy.String() != taskProxy || http.DefaultTransport != manager || manager.Count() != 1 {
		t.Fatalf("task egress or global pool changed unexpectedly: proxy=%v err=%v", proxy, err)
	}
}

func TestPrepareCodexKeepsAvailableStandaloneManager(t *testing.T) {
	plan := LifecyclePlan{Command: "pnpm", Args: []string{"add", "--global", "@openai/codex"}}
	opts := Options{
		Platform: "darwin", Arch: "arm64",
		LookPath:        func(string) (string, error) { return "", os.ErrNotExist },
		installManagers: map[string]bool{"pnpm:pnpm": true},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ready, cleanup, err := prepareSourceManager(ctx, plan, opts)
	defer cleanup()
	if err != nil || ready.preparedManager != nil {
		t.Fatalf("working standalone manager was replaced: %v", err)
	}
}
