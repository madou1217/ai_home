//go:build linux

package remoteworkspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

func TestDSHSessionCheckpointTransitions(t *testing.T) {
	profilePath := t.TempDir()
	statePath := t.TempDir()
	if err := os.Chmod(profilePath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(statePath, 0700); err != nil {
		t.Fatal(err)
	}
	profile, err := os.OpenRoot(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	state, err := os.OpenRoot(statePath)
	if err != nil {
		profile.Close()
		t.Fatal(err)
	}
	defer state.Close()
	controller := uuid.NewString()
	scope := execOwnerScope{Version: 1, Workspace: "workspace", Connector: "connector", RootIdentity: "root", Journal: uuid.NewString()}
	owner := &diskExecOwnership{root: state, scope: scope}
	store := &dshSessionStore{
		owner: owner, profile: profile, profilePath: profilePath,
		name: "native-dsh-session-" + controller + ".json",
		record: dshSessionRecord{
			Scope: scope, ControllerID: controller, Root: "/workspace", Account: "/account", Profile: profilePath,
			Node: "/usr/bin/node", Entry: "/opt/dsh/lib/bin.js", Model: "deepseek-v4-flash",
			PackageVersion: supportedDSHVersion, PolicyDigest: codexDigest([]byte(dshSessionPolicy)), Dirty: true,
		},
	}
	if err = store.save(store.record, true); err != nil {
		t.Fatal(err)
	}
	if err = store.commitNew("session-abc"); err != nil {
		t.Fatal(err)
	}
	if store.record.Dirty || store.record.Turns != 0 {
		t.Fatalf("new checkpoint = %+v", store.record)
	}
	if err = store.begin(); err != nil {
		t.Fatal(err)
	}
	if err = store.begin(); err == nil {
		t.Fatal("concurrent/unresolved turn admitted")
	}
	if err = store.settle(); err != nil {
		t.Fatal(err)
	}
	if store.record.Dirty || store.record.Turns != 1 {
		t.Fatalf("settled checkpoint = %+v", store.record)
	}
	if err = store.settle(); err == nil {
		t.Fatal("settled turn committed twice")
	}
	if err = store.begin(); err != nil {
		t.Fatal(err)
	}
	var persisted dshSessionRecord
	if err = owner.read(store.name, &persisted); err != nil {
		t.Fatal(err)
	}
	if !persisted.Dirty || persisted.Turns != 1 {
		t.Fatalf("unresolved checkpoint not durable: %+v", persisted)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestValidDSHSessionID(t *testing.T) {
	for _, id := range []string{"session-abc", "03540d99-25c8-4d1f-a692-519613b6f8ce"} {
		if !validDSHSessionID(id) {
			t.Fatalf("valid session id rejected: %q", id)
		}
	}
	for _, id := range []string{"", " leading", "trailing ", "a/b", "a\\\\b", "a\\nb", "a\\x00b"} {
		if validDSHSessionID(id) {
			t.Fatalf("unsafe session id accepted: %q", id)
		}
	}
}

func TestDSHRuntimeDigestBindsEveryAuditedComponent(t *testing.T) {
	root := t.TempDir()
	paths := []string{
		"package.json", "lib/bin.js",
		"node_modules/@deepseek-ai/dsh-acp-app/package.json",
		"node_modules/@deepseek-ai/dsh-acp-app/lib/index.js",
		"node_modules/@deepseek-ai/dsh-acp/package.json",
		"node_modules/@deepseek-ai/dsh-acp/lib/index.js",
		"node_modules/@deepseek-ai/dsh-base/package.json",
		"node_modules/@deepseek-ai/dsh-base/lib/index.js",
		"node_modules/@deepseek-ai/dsh-cordis-client-runner/package.json",
		"node_modules/@deepseek-ai/dsh-cordis-client-runner/lib/client.js",
	}
	for i, name := range paths {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("component-"+string(rune('a'+i))), 0600); err != nil {
			t.Fatal(err)
		}
	}
	entry := filepath.Join(root, "lib", "bin.js")
	first, err := dshRuntimeDigest(entry)
	if err != nil {
		t.Fatal(err)
	}
	second, err := dshRuntimeDigest(entry)
	if err != nil || first != second {
		t.Fatalf("unstable digest: %q %q %v", first, second, err)
	}
	target := filepath.Join(root, "node_modules/@deepseek-ai/dsh-base/lib/index.js")
	if err = os.WriteFile(target, []byte("changed-runtime"), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := dshRuntimeDigest(entry)
	if err != nil {
		t.Fatal(err)
	}
	if changed == first {
		t.Fatal("runtime component replacement did not change digest")
	}
}
func TestDSHRuntimeDigestRejectsMissingOrSymlinkedComponents(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "lib"), 0700); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(root, "lib", "bin.js")
	if err := os.WriteFile(entry, []byte("entry"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := dshRuntimeDigest(entry); err == nil {
		t.Fatal("missing runtime components accepted")
	}
	target := filepath.Join(root, "target")
	if err := os.WriteFile(target, []byte("component"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "package.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := dshRuntimeDigest(entry); err == nil {
		t.Fatal("symlinked package manifest accepted")
	}
}
