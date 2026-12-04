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

func TestUsageHistoryPruneCommand(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	if err := nativeagentrun.Register(home, "ar_0123456789abcdef0123456789abcdef", "codex", "acct_0123456789abcdef0123", time.Now()); err != nil {
		t.Fatal(err)
	}
	one, err := nativeagentrun.RecoverHistoryIndex(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	two, err := nativeagentrun.RecoverHistoryIndex(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	rt := commandRuntime{lookupEnv: func(name string) (string, bool) { return home, name == "AIH_HOME_DIR" }, stdout: &stdout}
	handled, err := runUsage(ctx, []string{"usage", "history-prune", "--json"}, rt)
	if !handled || err != nil {
		t.Fatalf("preview: %v %v", handled, err)
	}
	var preview nativeagentrun.HistoryPrunePreview
	if err = json.Unmarshal(stdout.Bytes(), &preview); err != nil || len(preview.Candidates) != 2 {
		t.Fatalf("preview=%s error=%v", stdout.String(), err)
	}
	var candidate nativeagentrun.HistoryPruneCandidate
	for _, c := range preview.Candidates {
		if c.Status == "eligible" {
			candidate = c
		}
	}
	if candidate.Generation != filepath.Base(filepath.Dir(one.Active)) || candidate.Confirmation == "" {
		t.Fatalf("candidate: %+v", candidate)
	}
	if _, err = os.Stat(one.Active); err != nil {
		t.Fatal("preview deleted index", err)
	}
	stdout.Reset()
	if _, err = runUsage(ctx, []string{"usage", "history-prune", "--apply", candidate.Generation}, rt); err == nil {
		t.Fatal("apply without confirmation accepted")
	}
	stdout.Reset()
	handled, err = runUsage(ctx, []string{"usage", "history-prune", "--apply", candidate.Generation, "--confirm", candidate.Confirmation, "--json"}, rt)
	if !handled || err != nil {
		t.Fatalf("apply: %v %v", handled, err)
	}
	var result nativeagentrun.HistoryPruneResult
	if err = json.Unmarshal(stdout.Bytes(), &result); err != nil || !result.Removed {
		t.Fatalf("result=%s error=%v", stdout.String(), err)
	}
	if _, err = os.Stat(two.Active); err != nil {
		t.Fatal("active index removed", err)
	}
}
