package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/nativeagentrun"
)

func TestUsageHistoryRecoverCommand(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	id := "ar_0123456789abcdef0123456789abcdef"
	if err := nativeagentrun.Register(home, id, "codex", "acct_0123456789abcdef0123", time.Now()); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(home, "run", "native-agent-runs.history.sqlite")
	damaged := []byte("broken")
	if err := os.WriteFile(original, damaged, 0600); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	rt := commandRuntime{lookupEnv: func(name string) (string, bool) { return home, name == "AIH_HOME_DIR" }, stdout: &stdout}
	handled, err := runUsage(ctx, []string{"usage", "history-recover", "--json"}, rt)
	if !handled || err != nil {
		t.Fatalf("handled=%v error=%v", handled, err)
	}
	var report nativeagentrun.HistoryRecovery
	if err = json.Unmarshal(stdout.Bytes(), &report); err != nil || report.Previous != original || report.Active == original || len(report.History.Entries) != 1 || report.History.Entries[0].RunID != id {
		t.Fatalf("report=%s err=%v", stdout.String(), err)
	}
	got, err := os.ReadFile(original)
	if err != nil || !bytes.Equal(got, damaged) {
		t.Fatalf("damaged evidence overwritten: %q %v", got, err)
	}
	handled, err = runUsage(ctx, []string{"usage", "history-recover", "--provider", "codex"}, rt)
	if !handled || err == nil {
		t.Fatal("unsupported flags accepted")
	}
	page, err := nativeagentrun.HistoryPage(ctx, home, "")
	if err != nil || len(page.Entries) != 1 || page.FirstCursor != report.History.FirstCursor {
		t.Fatalf("page=%+v %v", page, err)
	}
}
