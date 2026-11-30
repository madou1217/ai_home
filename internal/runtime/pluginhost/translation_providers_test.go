package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/translation"
)

func TestTranslationProviderPackages(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node executable not found")
	}
	repo := locateRepoRoot(t)
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ids := []string{"microsoft", "google", "deepl", "libretranslate"}
	specs := []PluginSpec{}
	for _, id := range ids {
		dir := filepath.Join(repo, "plugins", "translation-"+id)
		raw, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
		if err != nil {
			t.Fatal(err)
		}
		var manifest map[string]any
		if err = json.Unmarshal(raw, &manifest); err != nil {
			t.Fatal(err)
		}
		spec := NewPluginSpec(dir, "translation-"+id, "aih.translation."+id, "1.0.0", manifest, nil)
		code, err := os.ReadFile(spec.EntryPath)
		if err != nil {
			t.Fatal(err)
		}
		spec.Digest = fmt.Sprintf("%x", sha256.Sum256(append(raw, code...)))
		specs = append(specs, spec)
	}
	start := func() *Runtime {
		t.Helper()
		sock := filepath.Join(os.TempDir(), "aih-tr-"+newTicketID()[:12]+".sock")
		rt, err := NewRuntime(RuntimeOptions{AIHomeDir: home, RepoRoot: repo, NodePath: node, HostVersion: "1.0.0", SocketPath: sock})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = rt.Publish(ctx, specs, nil); err != nil {
			t.Fatal(err)
		}
		return rt
	}
	stop := func(rt *Runtime) {
		c, x := context.WithTimeout(context.Background(), 5*time.Second)
		defer x()
		if err := rt.Stop(c); err != nil {
			t.Error(err)
		}
	}
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Header.Get("Ocp-Apim-Subscription-Key") == "fixture-key":
			if r.URL.Path != "/translate" || r.URL.Query().Get("to") != "zh-Hans" || r.URL.Query().Get("from") != "en" || r.Header.Get("Ocp-Apim-Subscription-Region") != "test-region" || !strings.Contains(string(b), "Hello") {
				t.Errorf("Microsoft request invalid: %s %s", r.URL.Path, b)
			}
			fmt.Fprint(w, `[{"translations":[{"text":"微软译文"}]}]`)
		case r.Header.Get("X-Goog-Api-Key") == "fixture-key":
			if r.URL.Path != "/language/translate/v2" || !strings.Contains(string(b), `"target":"zh-CN"`) {
				t.Errorf("Google request invalid: %s %s", r.URL.Path, b)
			}
			fmt.Fprint(w, `{"data":{"translations":[{"translatedText":"谷歌译文"}]}}`)
		case r.Header.Get("Authorization") == "DeepL-Auth-Key fixture-key":
			if r.URL.Path != "/v2/translate" || !strings.Contains(string(b), `"target_lang":"ZH-HANS"`) {
				t.Errorf("DeepL request invalid: %s %s", r.URL.Path, b)
			}
			fmt.Fprint(w, `{"translations":[{"text":"DeepL 译文","billed_characters":5}]}`)
		case r.URL.Path == "/translate":
			if !strings.Contains(string(b), `"target":"zh"`) || !strings.Contains(string(b), `"api_key":"fixture-key"`) {
				t.Errorf("LibreTranslate request invalid: %s", b)
			}
			fmt.Fprint(w, `{"translatedText":"LibreTranslate 译文"}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	db := filepath.Join(home, "app-state.db")
	rt := start()
	defer func() {
		if rt != nil {
			stop(rt)
		}
	}()
	getSnapshot := func() translation.PluginSnapshot { return (&Service{runtime: rt}).AcquireTranslationProviders(ctx) }
	snap := getSnapshot()
	if len(snap.Providers) != len(ids) {
		snap.Close()
		t.Fatalf("providers=%d, want %d", len(snap.Providers), len(ids))
	}
	run := func(s translation.PluginSnapshot, id, op string) translation.RunResult {
		return translation.RunCachedRoutes(ctx, translation.ExecuteRouteInput{Text: "Hello", Source: "en", Target: "zh-Hans"}, translation.RunOptions{DatabasePath: db, Plugins: s, Operation: op, Routes: []translation.Route{{ID: "r", Provider: "plugin-" + id, Model: "default", Enabled: true, Operations: []string{"selection", "batch", "page", "replace"}}}}, translation.CachePolicy{Enabled: true, Days: 7, Scope: "fixture-scope"}, nil)
	}
	for _, id := range ids {
		p := snap.Providers["plugin-"+id]
		if p.Revision == "" || p.Descriptor.Capabilities.Streaming {
			t.Fatalf("bad descriptor for %s", id)
		}
		config := map[string]any{"endpoint": srv.URL, "apiKey": "fixture-key"}
		if id == "microsoft" {
			config["region"] = "test-region"
		}
		if _, err := translation.WriteProviderConfig(ctx, db, p.Descriptor, config, time.Now()); err != nil {
			t.Fatal(err)
		}
		for _, op := range []string{"selection", "page", "replace", "batch"} {
			result := run(snap, id, op)
			if !result.OK || result.Text == "" {
				t.Fatalf("%s/%s: %+v", id, op, result.Error)
			}
		}
	}
	if calls.Load() != 16 {
		t.Fatalf("upstream calls=%d, expected four per independently installed provider (operation-specific cache)", calls.Load())
	}
	snap.Close()
	stop(rt)
	rt = nil
	rt = start()
	snap = getSnapshot()
	defer snap.Close()
	for _, id := range ids {
		result := run(snap, id, "selection")
		if !result.OK || !result.Cached {
			t.Fatalf("persisted cache miss after restart: %s %+v", id, result.Error)
		}
	}
	if calls.Load() != 16 {
		t.Fatal("cache issued an upstream request after restart")
	}
	p := snap.Providers["plugin-microsoft"]
	if _, err := translation.WriteProviderConfig(ctx, db, p.Descriptor, map[string]any{"region": "test-region"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Changing the artifact revision must not reuse a previous translation.
	p.Revision += "new"
	snap.Providers["plugin-microsoft"] = p
	result := run(snap, "microsoft", "selection")
	if !result.OK || result.Cached || calls.Load() != 17 {
		t.Fatalf("revision change did not invalidate: %+v calls=%d", result, calls.Load())
	}
}
