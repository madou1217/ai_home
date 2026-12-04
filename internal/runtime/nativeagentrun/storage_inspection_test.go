package nativeagentrun

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/madou1217/ai_home/core/usageledger"
)

const testAccount = "acct_0123456789abcdef0123"

func testRunID(i int) string { return fmt.Sprintf("ar_%032x", i) }

func TestInspectStoragePreservesReceiptsAndEvidence(t *testing.T) {
	home := t.TempDir()
	cutoff := time.UnixMilli(1700000000000)
	for i, at := range []time.Time{cutoff.Add(-time.Millisecond), cutoff, cutoff.Add(time.Millisecond)} {
		if err := Register(home, testRunID(i), "codex", testAccount, at); err != nil {
			t.Fatal(err)
		}
	}
	root := base(home)
	bad := filepath.Join(root, testRunID(3))
	if err := os.Mkdir(bad, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "launch.json"), []byte("{bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "unrelated"), []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, testRunID(0)), filepath.Join(root, testRunID(4))); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, testRunID(0), "launch.json"), root+".history.sqlite"); err != nil {
		t.Fatal(err)
	}
	var receiptBytes int64
	for i := 0; i < 3; i++ {
		s, err := os.Stat(filepath.Join(root, testRunID(i), "launch.json"))
		if err != nil {
			t.Fatal(err)
		}
		receiptBytes += s.Size()
	}
	if err := Bind(home, testRunID(0), "codex", "12345678-1234-4234-8234-123456789abc", testAccount); err != nil {
		t.Fatal(err)
	}
	got, err := InspectStorage(context.Background(), home, cutoff.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if got.Examined != 6 || got.Valid != 3 || got.Older != 1 || got.Skipped != 3 || got.Truncated || got.ReceiptBytes != receiptBytes || !got.Index.Incomplete || got.Index.Files != 0 {
		t.Fatalf("unexpected report: %+v", got)
	}
	r, err := Lookup(home, testRunID(0))
	if err != nil || len(r.Sessions) != 1 {
		t.Fatalf("association lost: %+v %v", r, err)
	}
	if b, err := os.ReadFile(filepath.Join(bad, "launch.json")); err != nil || string(b) != "{bad" {
		t.Fatalf("damaged receipt changed: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "unrelated")); err != nil || string(b) != "preserve" {
		t.Fatalf("unrelated file changed: %q %v", b, err)
	}
	if s, err := os.Lstat(root + ".history.sqlite"); err != nil || s.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink changed: %v %v", s, err)
	}
}

func TestInspectStorageBoundAndCancellation(t *testing.T) {
	home := t.TempDir()
	root := base(home)
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= usageledger.RunHistoryScanLimit; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("invalid-%d", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := InspectStorage(context.Background(), home, 1)
	if err != nil || !got.Truncated || got.Examined != usageledger.RunHistoryScanLimit || got.Skipped != got.Examined || got.Valid != 0 {
		t.Fatalf("bounded report: %+v %v", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err = InspectStorage(ctx, home, 1)
	if err != nil || !got.Truncated || got.Examined != 0 {
		t.Fatalf("cancelled report: %+v %v", got, err)
	}
}

func TestInspectSQLiteFilesLogicalSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index")
	for suffix, contents := range map[string]string{"": "abc", "-wal": "12345", "-shm": "x"} {
		if err := os.WriteFile(path+suffix, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(path+"-journal", 0700); err != nil {
		t.Fatal(err)
	}
	got := InspectSQLiteFiles(path)
	if got.Files != 3 || got.LogicalBytes != 9 || !got.Incomplete {
		t.Fatalf("file report: %+v", got)
	}
}
