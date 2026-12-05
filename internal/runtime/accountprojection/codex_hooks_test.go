package accountprojection

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestProjectCodexHooksLinksOnlyMissingAccountFile(t *testing.T) {
	sourceRoot := t.TempDir()
	hostRoot := t.TempDir()
	hostHooks := filepath.Join(hostRoot, "hooks.json")
	sourceHooks := filepath.Join(sourceRoot, "hooks.json")
	want := []byte("{\"hooks\":{\"SessionStart\":[]}}\n")
	if err := os.WriteFile(hostHooks, want, 0o600); err != nil {
		t.Fatal(err)
	}

	provisioner := &Provisioner{linker: NewLinker()}
	if err := provisioner.projectCodexHooks(sourceRoot, hostRoot); err != nil {
		t.Fatalf("project missing hooks.json: %v", err)
	}
	assertSameFile(t, sourceHooks, hostHooks)
	if got, err := os.ReadFile(sourceHooks); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("projected hooks = %q, %v; want %q", got, err, want)
	}

	// Repeated preparation must be idempotent and keep the same managed link.
	if err := provisioner.projectCodexHooks(sourceRoot, hostRoot); err != nil {
		t.Fatalf("repeat projection: %v", err)
	}
	assertSameFile(t, sourceHooks, hostHooks)
}

func TestProjectCodexHooksPreservesExistingAccountLocalFile(t *testing.T) {
	sourceRoot := t.TempDir()
	hostRoot := t.TempDir()
	sourceHooks := filepath.Join(sourceRoot, "hooks.json")
	hostHooks := filepath.Join(hostRoot, "hooks.json")
	accountBytes := []byte("{\"hooks\":{\"account-local\":[]}}\n")
	hostBytes := []byte("{\"hooks\":{\"host-managed\":[]}}\n")
	if err := os.WriteFile(sourceHooks, accountBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hostHooks, hostBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	provisioner := &Provisioner{linker: NewLinker()}
	if err := provisioner.projectCodexHooks(sourceRoot, hostRoot); err != nil {
		t.Fatalf("project existing account-local hooks: %v", err)
	}
	if got, err := os.ReadFile(sourceHooks); err != nil || !bytes.Equal(got, accountBytes) {
		t.Fatalf("account-local hooks changed: %q, %v", got, err)
	}
	if got, err := os.ReadFile(hostHooks); err != nil || !bytes.Equal(got, hostBytes) {
		t.Fatalf("host hooks changed: %q, %v", got, err)
	}
	info, err := os.Lstat(sourceHooks)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("account-local hooks must remain a regular file: info=%v err=%v", info, err)
	}
}

func TestProjectCodexHooksPreservesUnmanagedAccountLink(t *testing.T) {
	sourceRoot := t.TempDir()
	hostRoot := t.TempDir()
	unrelated := filepath.Join(sourceRoot, "account-hooks.json")
	sourceHooks := filepath.Join(sourceRoot, "hooks.json")
	hostHooks := filepath.Join(hostRoot, "hooks.json")
	unrelatedBytes := []byte("{\"hooks\":{\"private\":[]}}\n")
	if err := os.WriteFile(unrelated, unrelatedBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hostHooks, []byte("{\"hooks\":{}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(unrelated, sourceHooks); err != nil {
		t.Skipf("file symlinks are unavailable: %v", err)
	}

	provisioner := &Provisioner{linker: NewLinker()}
	if err := provisioner.projectCodexHooks(sourceRoot, hostRoot); err != nil {
		t.Fatalf("project with unmanaged link: %v", err)
	}
	gotTarget, err := os.Readlink(sourceHooks)
	if err != nil || gotTarget != unrelated {
		t.Fatalf("unmanaged link target = %q, %v; want %q", gotTarget, err, unrelated)
	}
	if got, err := os.ReadFile(sourceHooks); err != nil || !bytes.Equal(got, unrelatedBytes) {
		t.Fatalf("unmanaged link content changed: %q, %v", got, err)
	}
}

func TestProjectCodexHooksRemovesOnlyManagedDanglingLink(t *testing.T) {
	t.Run("managed link", func(t *testing.T) {
		sourceRoot := t.TempDir()
		hostRoot := t.TempDir()
		sourceHooks := filepath.Join(sourceRoot, "hooks.json")
		hostHooks := filepath.Join(hostRoot, "hooks.json")
		if err := os.Symlink(hostHooks, sourceHooks); err != nil {
			t.Skipf("file symlinks are unavailable: %v", err)
		}

		provisioner := &Provisioner{linker: NewLinker()}
		if err := provisioner.projectCodexHooks(sourceRoot, hostRoot); err != nil {
			t.Fatalf("remove dangling managed link: %v", err)
		}
		if _, err := os.Lstat(sourceHooks); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("managed dangling link still exists: %v", err)
		}
	})

	t.Run("unmanaged link", func(t *testing.T) {
		sourceRoot := t.TempDir()
		hostRoot := t.TempDir()
		sourceHooks := filepath.Join(sourceRoot, "hooks.json")
		unrelated := filepath.Join(sourceRoot, "not-host-hooks.json")
		if err := os.Symlink(unrelated, sourceHooks); err != nil {
			t.Skipf("file symlinks are unavailable: %v", err)
		}

		provisioner := &Provisioner{linker: NewLinker()}
		if err := provisioner.projectCodexHooks(sourceRoot, hostRoot); err != nil {
			t.Fatalf("preserve dangling unmanaged link: %v", err)
		}
		gotTarget, err := os.Readlink(sourceHooks)
		if err != nil || gotTarget != unrelated {
			t.Fatalf("unmanaged dangling link = %q, %v; want %q", gotTarget, err, unrelated)
		}
	})
}

func TestProjectCodexHooksSkipsMissingOrNonRegularHostFile(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		assertNoCodexHookLink(t, func(hostHooks string) {})
	})

	t.Run("directory", func(t *testing.T) {
		assertNoCodexHookLink(t, func(hostHooks string) {
			if err := os.Mkdir(hostHooks, 0o700); err != nil {
				t.Fatal(err)
			}
		})
	})

	t.Run("symlink", func(t *testing.T) {
		assertNoCodexHookLink(t, func(hostHooks string) {
			target := filepath.Join(filepath.Dir(hostHooks), "real-hooks.json")
			if err := os.WriteFile(target, []byte("{\"hooks\":{}}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, hostHooks); err != nil {
				t.Skipf("file symlinks are unavailable: %v", err)
			}
		})
	})
}

func TestProjectCodexHooksIsNoopWhenRootsAreSame(t *testing.T) {
	root := t.TempDir()
	hooks := filepath.Join(root, "hooks.json")
	want := []byte("{\"hooks\":{\"same-root\":[]}}\n")
	if err := os.WriteFile(hooks, want, 0o600); err != nil {
		t.Fatal(err)
	}

	provisioner := &Provisioner{linker: NewLinker()}
	if err := provisioner.projectCodexHooks(root, root); err != nil {
		t.Fatalf("same-root projection: %v", err)
	}
	if got, err := os.ReadFile(hooks); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("same-root hooks changed: %q, %v", got, err)
	}
}

func assertNoCodexHookLink(t *testing.T, prepareHost func(string)) {
	t.Helper()
	sourceRoot := t.TempDir()
	hostRoot := t.TempDir()
	sourceHooks := filepath.Join(sourceRoot, "hooks.json")
	hostHooks := filepath.Join(hostRoot, "hooks.json")
	prepareHost(hostHooks)

	provisioner := &Provisioner{linker: NewLinker()}
	if err := provisioner.projectCodexHooks(sourceRoot, hostRoot); err != nil {
		t.Fatalf("project non-regular/missing host hooks: %v", err)
	}
	if _, err := os.Lstat(sourceHooks); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected projected hooks entry: %v", err)
	}
}

func assertSameFile(t *testing.T, left, right string) {
	t.Helper()
	leftInfo, err := os.Stat(left)
	if err != nil {
		t.Fatalf("stat projected hooks %s: %v", left, err)
	}
	rightInfo, err := os.Stat(right)
	if err != nil {
		t.Fatalf("stat host hooks %s: %v", right, err)
	}
	if !os.SameFile(leftInfo, rightInfo) {
		t.Fatalf("%s and %s do not resolve to the same file", left, right)
	}
}
