package aihserver

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDesktopRepositoryRootDistributionWithoutSource(t *testing.T) {
	root := t.TempDir()
	executableDir := filepath.Join(root, "bin", "native", "win32-x64")
	if err := os.MkdirAll(executableDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "BUILD_INFO.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := findDesktopRepositoryRoot([]string{executableDir}, "windows")
	if err != nil || got != root {
		t.Fatalf("Windows distribution not found: %q %v", got, err)
	}
	if _, err := findDesktopRepositoryRoot([]string{executableDir}, "darwin"); err == nil {
		t.Fatal("Windows distribution selected as macOS source")
	}
}
func TestDesktopRepositoryRootSource(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "native", "translation")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.swift"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := findDesktopRepositoryRoot([]string{dir}, "darwin")
	if err != nil || got != root {
		t.Fatalf("source not found: %q %v", got, err)
	}
}
