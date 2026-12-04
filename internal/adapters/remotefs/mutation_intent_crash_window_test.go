//go:build darwin || linux || windows

package remotefs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const (
	intentCrashHelperEnv  = "AIH_REMOTEFS_INTENT_CRASH_HELPER"
	intentCrashRootEnv    = "AIH_REMOTEFS_INTENT_CRASH_ROOT"
	intentCrashStateEnv   = "AIH_REMOTEFS_INTENT_CRASH_STATE"
	intentCrashRequestEnv = "AIH_REMOTEFS_INTENT_CRASH_REQUEST"
	intentCrashMarker     = "MUTATION_APPLIED_BEFORE_JOURNAL_FINISH"
)

// The child exits from afterApplyForTest, after the filesystem operation and
// its fsync/read-back succeeded but before the Journal terminal outcome commits.
func TestMutationIntentCrashWindowHelper(t *testing.T) {
	if os.Getenv(intentCrashHelperEnv) != "1" {
		return
	}
	root, state := os.Getenv(intentCrashRootEnv), os.Getenv(intentCrashStateEnv)
	encoded := os.Getenv(intentCrashRequestEnv)
	requestJSON, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	var request p.MutationRequest
	if err = json.Unmarshal(requestJSON, &request); err != nil {
		t.Fatal(err)
	}
	m, err := NewMutator(context.Background(), root, state, "intent-crash-window-test")
	if err != nil {
		t.Fatal(err)
	}
	m.afterApplyForTest = func() {
		fmt.Println(intentCrashMarker)
		os.Exit(0)
	}
	if _, err = m.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	t.Fatal("crash injection hook did not terminate the helper process")
}

func TestMutationAppliedBeforeJournalFinishRemainsUnresolvedAfterProcessExit(t *testing.T) {
	ctx := context.Background()
	root, state, opened := newWriterRecoveryFixture(t)
	id := uuid.NewString()
	request := p.MutationRequest{
		ID: id, Operation: p.MutationWrite, Path: opened.Path,
		ParentIdentity: opened.ParentIdentity, Expected: &opened.Expected,
		Offset: 0, Data: []byte("applied-before-journal-finish"),
	}
	requestJSON, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, os.Args[0], "-test.run=^TestMutationIntentCrashWindowHelper$")
	cmd.Env = append(os.Environ(),
		intentCrashHelperEnv+"=1",
		intentCrashRootEnv+"="+root,
		intentCrashStateEnv+"="+state,
		intentCrashRequestEnv+"="+base64.StdEncoding.EncodeToString(requestJSON),
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("crash helper: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), intentCrashMarker) {
		t.Fatalf("helper did not exit at the post-apply/pre-Finish boundary: %s", output)
	}

	filePath := filepath.Join(root, opened.Path)
	actual, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(actual) != string(request.Data) {
		t.Fatalf("file after helper exit = %q, want applied bytes %q", actual, request.Data)
	}
	// Change the same inode after the crash. Any accidental replay of the
	// unresolved intent would overwrite this marker with request.Data.
	marker := []byte("external-change-after-uncertain-commit")
	if err = os.WriteFile(filePath, marker, 0600); err != nil {
		t.Fatal(err)
	}

	recovered, err := NewMutator(ctx, root, state, "intent-crash-window-test")
	if err != nil {
		t.Fatalf("reopen authority with unresolved intent: %v", err)
	}
	defer recovered.Close()
	outcome, err := recovered.Outcome(ctx, id)
	if err != nil || outcome.ID != id || outcome.State != journal.Intent {
		t.Fatalf("journal outcome after crash = (%+v, %v), want the durable Intent", outcome, err)
	}
	if err = recovered.WriteReady(ctx); !errors.Is(err, journal.ErrUnresolved) {
		t.Fatalf("WriteReady after uncertain mutation = %v, want ErrUnresolved", err)
	}
	if _, err = recovered.Execute(ctx, request); !errors.Is(err, journal.ErrUnresolved) {
		t.Fatalf("same-ID replay after uncertain mutation = %v, want ErrUnresolved", err)
	}
	newRequest := request
	newRequest.ID = uuid.NewString()
	if _, err = recovered.Execute(ctx, newRequest); !errors.Is(err, journal.ErrUnresolved) {
		t.Fatalf("new write after uncertain mutation = %v, want ErrUnresolved", err)
	}
	actual, err = os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(actual) != string(marker) {
		t.Fatalf("blocked retry replayed the unresolved write: got %q, want marker %q", actual, marker)
	}
}
