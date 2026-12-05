package providercli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func TestEnsureCodexLoopbackProxyBypassPreservesExistingProxyAndBypassEntries(t *testing.T) {
	environment := []string{
		"HTTP_PROXY=http://127.0.0.1:17893",
		"HTTPS_PROXY=http://127.0.0.1:17893",
		"ALL_PROXY=http://127.0.0.1:17893",
		"NO_PROXY=example.com,127.0.0.1",
		"no_proxy=localhost,.internal.example",
	}

	got := ensureCodexLoopbackProxyBypass(environment)
	for name, want := range map[string]string{
		"HTTP_PROXY":  "http://127.0.0.1:17893",
		"HTTPS_PROXY": "http://127.0.0.1:17893",
		"ALL_PROXY":   "http://127.0.0.1:17893",
		"NO_PROXY":    "example.com,127.0.0.1,localhost,::1",
	} {
		if value, ok := environmentValue(got, name); !ok || value != want {
			t.Fatalf("%s = %q, present=%t; want %q (env=%#v)", name, value, ok, want, got)
		}
	}
	if runtime.GOOS != "windows" {
		if value, ok := environmentValue(got, "no_proxy"); !ok || value != "localhost,.internal.example,127.0.0.1,::1" {
			t.Fatalf("no_proxy = %q, present=%t; env=%#v", value, ok, got)
		}
	}
}

func TestEnsureCodexLoopbackProxyBypassCreatesMissingValues(t *testing.T) {
	got := ensureCodexLoopbackProxyBypass([]string{"HTTP_PROXY=http://proxy:8080"})
	for _, name := range []string{"NO_PROXY", "no_proxy"} {
		value, ok := environmentValue(got, name)
		if !ok {
			t.Fatalf("%s missing from %#v", name, got)
		}
		for _, host := range codexLoopbackProxyBypass {
			if !strings.Contains(","+value+",", ","+host+",") {
				t.Fatalf("%s does not contain %q: %q", name, host, value)
			}
		}
	}
}

func TestEnsureCodexLoopbackProxyBypassDeduplicatesAndHonorsWildcard(t *testing.T) {
	got := ensureCodexLoopbackProxyBypass([]string{
		"NO_PROXY=*,localhost,localhost",
		"no_proxy=*.example.com,*",
	})
	upper, _ := environmentValue(got, "NO_PROXY")
	if upper != "*,localhost" {
		t.Fatalf("NO_PROXY = %q", upper)
	}
	if runtime.GOOS != "windows" {
		lower, _ := environmentValue(got, "no_proxy")
		if lower != "*.example.com,*" {
			t.Fatalf("no_proxy = %q", lower)
		}
	}
}

type captureCodexProxyProcessFactory struct {
	environment []string
}

func (factory *captureCodexProxyProcessFactory) Start(_ context.Context, spec processSpec) (processHandle, error) {
	factory.environment = append([]string(nil), spec.env...)
	return captureCodexProxyProcess{}, nil
}

type captureCodexProxyProcess struct{}

func (captureCodexProxyProcess) Wait() error              { return nil }
func (captureCodexProxyProcess) Signal(_ os.Signal) error { return nil }
func (captureCodexProxyProcess) Kill() error              { return nil }

func TestRunProviderProcessAddsLoopbackBypassForCodexOnly(t *testing.T) {
	for _, testCase := range []struct {
		providerID string
		wantBypass bool
	}{
		{providerID: "codex", wantBypass: true},
		{providerID: "claude", wantBypass: false},
	} {
		factory := &captureCodexProxyProcessFactory{}
		runner := &Runner{
			stdin:     strings.NewReader(""),
			stdout:    io.Discard,
			stderr:    io.Discard,
			environ:   func() []string { return []string{"HTTP_PROXY=http://127.0.0.1:17893"} },
			processes: factory,
		}
		if err := runner.runProviderProcess(context.Background(), testCase.providerID, "/bin/true", nil, nil); err != nil {
			t.Fatalf("provider %s: runProviderProcess() error = %v", testCase.providerID, err)
		}
		value, exists := environmentValue(factory.environment, "NO_PROXY")
		if testCase.wantBypass {
			if !exists || !strings.Contains(","+value+",", ",127.0.0.1,") {
				t.Fatalf("provider %s missing loopback bypass: %#v", testCase.providerID, factory.environment)
			}
		} else if exists {
			t.Fatalf("provider %s unexpectedly changed NO_PROXY: %#v", testCase.providerID, factory.environment)
		}
	}
}

// The child process starts with a fresh net/http ProxyFromEnvironment cache.
// This proves the injected NO_PROXY values bypass a real local HTTP proxy,
// rather than merely asserting that the environment string looks correct.
func TestEnsureCodexLoopbackProxyBypassRoutesLoopbackHTTPDirectly(t *testing.T) {
	const helperFlag = "AIH_CODEX_PROXY_BYPASS_HELPER"
	const targetEnv = "AIH_CODEX_PROXY_BYPASS_TARGET"
	if os.Getenv(helperFlag) == "1" {
		response, err := http.Get(os.Getenv(targetEnv))
		if err != nil {
			t.Fatalf("loopback request failed: %v", err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusOK || string(body) != "LOCAL_MCP_ENDPOINT_OK" {
			t.Fatalf("loopback response = %d %q", response.StatusCode, body)
		}
		return
	}

	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyHits.Add(1)
		http.Error(w, "proxy must not receive loopback MCP traffic", http.StatusBadGateway)
	}))
	defer proxy.Close()

	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		_, _ = io.WriteString(w, "LOCAL_MCP_ENDPOINT_OK")
	}))
	defer target.Close()

	environment := make([]string, 0, len(os.Environ())+8)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(name, "REQUEST_METHOD") {
			continue
		}
		environment = append(environment, entry)
	}
	for name, value := range map[string]string{
		"HTTP_PROXY":  proxy.URL,
		"HTTPS_PROXY": proxy.URL,
		"ALL_PROXY":   proxy.URL,
		"NO_PROXY":    "",
		"no_proxy":    "",
		helperFlag:    "1",
		targetEnv:     target.URL,
	} {
		environment = setEnvironmentValue(environment, name, value)
	}
	environment = ensureCodexLoopbackProxyBypass(environment)

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable, "-test.run=^TestEnsureCodexLoopbackProxyBypassRoutesLoopbackHTTPDirectly$")
	command.Env = environment
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("child request failed: %v\n%s", err, output)
	}
	if got := targetHits.Load(); got != 1 {
		t.Fatalf("local MCP endpoint hits = %d, want 1 (child output: %s)", got, output)
	}
	if got := proxyHits.Load(); got != 0 {
		t.Fatalf("proxy received %d loopback requests, want 0", got)
	}
}
