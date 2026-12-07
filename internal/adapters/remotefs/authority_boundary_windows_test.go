//go:build windows

package remotefs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/windows"
)

func requireWindowsProtocolCode(t *testing.T, err error, want string) {
	t.Helper()
	var protocol *p.ProtocolError
	if !errors.As(err, &protocol) {
		t.Fatalf("error %v is not a protocol error; want code %q", err, want)
	}
	if protocol.Code != want {
		t.Fatalf("protocol code=%q want=%q (error: %v)", protocol.Code, want, err)
	}
}

func TestWindowsAuthorityRejectsJunctionTraversalAndReadlink(t *testing.T) {
	base := t.TempDir()
	rootPath := newWinPrivateTestDir(t, base, "workspace")
	outsidePath := newWinPrivateTestDir(t, base, "outside")
	if err := os.WriteFile(filepath.Join(outsidePath, "secret.txt"), []byte("outside-authority"), 0600); err != nil {
		t.Fatal(err)
	}

	junctionPath := filepath.Join(rootPath, "escape")
	quotePS := func(value string) string {
		return "'" + strings.ReplaceAll(value, "'", "''") + "'"
	}
	script := "New-Item -ItemType Junction -Path " + quotePS(junctionPath) +
		" -Target " + quotePS(outsidePath) + " | Out-Null"
	output, err := exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	if err != nil {
		t.Fatalf("NTFS directory junction creation failed: %v: %s", err, strings.TrimSpace(string(output)))
	}
	t.Logf("created NTFS junction %s -> %s", junctionPath, outsidePath)

	authority, err := NewAuthority(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer authority.Close()

	_, _, err = authority.open(
		p.MountPathRequest{Path: "escape"},
		windows.FILE_GENERIC_READ,
		windows.FILE_DIRECTORY_FILE,
	)
	requireWindowsProtocolCode(t, err, p.CodePathOutsideWorkspace)

	_, _, err = authority.open(
		p.MountPathRequest{Path: "escape/secret.txt"},
		windows.FILE_GENERIC_READ,
		windows.FILE_NON_DIRECTORY_FILE,
	)
	if err == nil {
		t.Fatal("authority followed a directory junction outside the workspace")
	}

	_, err = authority.Execute(context.Background(), p.OperationMountReadlink, nil)
	requireWindowsProtocolCode(t, err, p.CodeUnsupportedOperation)

	if got, readErr := os.ReadFile(filepath.Join(outsidePath, "secret.txt")); readErr != nil || string(got) != "outside-authority" {
		t.Fatalf("outside sentinel changed: %q err=%v", got, readErr)
	}
}

func TestWindowsAuthorityRejectsExternalHardLinkAliases(t *testing.T) {
	base := t.TempDir()
	rootPath := newWinPrivateTestDir(t, base, "workspace")
	outsidePath := newWinPrivateTestDir(t, base, "outside")
	insideFile := filepath.Join(rootPath, "inside.txt")
	outsideAlias := filepath.Join(outsidePath, "alias.txt")
	if err := os.WriteFile(insideFile, []byte("single-authority-object"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(insideFile, outsideAlias); err != nil {
		t.Fatalf("NTFS hard-link fixture creation failed: %v", err)
	}
	t.Logf("created NTFS hard link %s -> %s", outsideAlias, insideFile)

	authority, err := NewAuthority(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer authority.Close()

	_, err = authority.lookup(p.MountPathRequest{Path: "inside.txt"})
	requireWindowsProtocolCode(t, err, p.CodePathOutsideWorkspace)

	if got, readErr := os.ReadFile(outsideAlias); readErr != nil || string(got) != "single-authority-object" {
		t.Fatalf("external hard-link sentinel changed: %q err=%v", got, readErr)
	}
}
