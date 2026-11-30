//go:build linux

package distributioninstall

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLauncherRuntimePreflight(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		present, headless, fail bool
	}{
		{name: "already-present", present: true},
		{name: "headless", headless: true},
		{name: "resolve-missing"},
		{name: "install-failure", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("PATH", root)
			t.Setenv("AIH_TEST_ROOT", root)
			t.Setenv("DISPLAY", ":99")
			t.Setenv("WAYLAND_DISPLAY", "")
			if tc.headless {
				t.Setenv("DISPLAY", "")
			}
			if tc.present {
				if err := os.WriteFile(filepath.Join(root, "present"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.fail {
				t.Setenv("AIH_TEST_FAIL", "1")
			} else {
				t.Setenv("AIH_TEST_FAIL", "")
			}
			tools := map[string]string{
				"ldd":     "#!/bin/sh\nif [ -f \"$AIH_TEST_ROOT/present\" ]; then echo 'libgtk-4.so.1 => /usr/lib/libgtk-4.so.1'; else echo 'libgtk-4.so.1 => not found'; fi\n",
				"sudo":    "#!/bin/sh\nexec \"$@\"\n",
				"apt-get": "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$AIH_TEST_ROOT/commands\"\nif [ \"$1\" = install ]; then if [ \"$AIH_TEST_FAIL\" = 1 ]; then exit 7; fi; : > \"$AIH_TEST_ROOT/present\"; fi\n",
			}
			for name, body := range tools {
				if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
			}
			var out bytes.Buffer
			err := ensureLauncherRuntime(context.Background(), Options{PackageRoot: root, Output: &out}, Build{})
			if (err != nil) != tc.fail {
				t.Fatalf("unexpected result: %v; output %s", err, out.String())
			}
			raw, _ := os.ReadFile(filepath.Join(root, "commands"))
			if tc.headless || tc.present {
				if len(raw) != 0 {
					t.Fatalf("unneeded package install: %s", raw)
				}
				return
			}
			log := string(raw)
			if !strings.Contains(log, "update") || !strings.Contains(log, "libwebkitgtk-6.0-4") || strings.Contains(log, "-dev") || strings.Contains(log, "build-essential") {
				t.Fatalf("incorrect dependency plan: %s", log)
			}
		})
	}
}

// Opt in only inside a disposable integration-test container. This invokes
// the real package manager; normal unit tests never change the host.
func TestLauncherRuntimeRealInstall(t *testing.T) {
	binary := os.Getenv("AIH_TEST_REAL_RUNTIME_BINARY")
	if binary == "" {
		t.Skip("requires isolated disposable Linux container")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("absolute binary path required")
	}
	if _, err := os.Stat(binary); err != nil {
		t.Fatal(err)
	}
	var b Build
	b.GoCore.Launcher.Binary = filepath.Base(binary)
	err := ensureLauncherRuntime(context.Background(), Options{PackageRoot: filepath.Dir(binary), Output: os.Stdout}, b)
	if err != nil {
		t.Fatal(err)
	}
}
