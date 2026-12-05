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
	authorityRestartHelperEnv  = "AIH_REMOTEFS_AUTHORITY_RESTART_HELPER"
	authorityRestartRootEnv    = "AIH_REMOTEFS_AUTHORITY_RESTART_ROOT"
	authorityRestartStateEnv   = "AIH_REMOTEFS_AUTHORITY_RESTART_STATE"
	authorityRestartRequestEnv = "AIH_REMOTEFS_AUTHORITY_RESTART_REQUEST"
)

func TestMutationOutcomeAndReplaySurviveAuthorityRestartAfterLostResponse(t *testing.T) {
	if os.Getenv(authorityRestartHelperEnv) == "1" {
		if err := commitMutationAndExitAuthorityProcess(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		// Intentionally bypass Mutator.Close: the parent process must recover
		// the durable outcome after the authority process exits unexpectedly.
		fmt.Println("AUTHORITY_MUTATION_COMMITTED_BEFORE_PROCESS_EXIT")
		os.Exit(0)
	}

	ctx := context.Background()
	root, state, opened := newWriterRecoveryFixture(t)
	id := uuid.NewString()
	request := p.MutationRequest{
		ID: id, Operation: p.MutationWrite, Path: opened.Path,
		ParentIdentity: opened.ParentIdentity, Expected: &opened.Expected,
		Offset: 0, Data: []byte("committed-once"),
	}
	requestJSON, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, os.Args[0], "-test.run=^TestMutationOutcomeAndReplaySurviveAuthorityRestartAfterLostResponse$")
	cmd.Env = append(os.Environ(),
		authorityRestartHelperEnv+"=1",
		authorityRestartRootEnv+"="+root,
		authorityRestartStateEnv+"="+state,
		authorityRestartRequestEnv+"="+base64.StdEncoding.EncodeToString(requestJSON),
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("authority helper process failed: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "AUTHORITY_MUTATION_COMMITTED_BEFORE_PROCESS_EXIT") {
		t.Fatalf("authority helper did not confirm commit before exit: %s", output)
	}

	filePath := filepath.Join(root, opened.Path)
	// The helper process exited without closing Mutator or returning a response.
	// Change the file before recovery: replaying the old write would destroy it.
	if err = os.WriteFile(filePath, []byte("external-change"), 0600); err != nil {
		t.Fatal(err)
	}

	second, err := NewMutator(ctx, root, state, "authority-restart-test")
	if err != nil {
		t.Fatalf("reopen authority after process exit: %v", err)
	}
	defer second.Close()

	outcome, err := second.MutationOutcome(ctx, p.MountMutationOutcomeRequest{ID: id})
	if err != nil || outcome.ID != id || outcome.State != "committed" || outcome.Written != len(request.Data) {
		t.Fatalf("outcome after process exit = (%+v, %v), want persisted committed receipt", outcome, err)
	}

	replayed, err := second.Execute(ctx, request)
	if err != nil || replayed.ID != id || replayed.State != "committed" || replayed.Written != len(request.Data) {
		t.Fatalf("same-ID replay after process exit = (%+v, %v), want original committed result", replayed, err)
	}
	actual, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(actual) != "external-change" {
		t.Fatalf("same-ID replay re-executed the mutation: file=%q", actual)
	}

	changed := request
	changed.Data = []byte("different-payload")
	if _, err = second.Execute(ctx, changed); !errors.Is(err, journal.ErrIdentityConflict) {
		t.Fatalf("same ID with changed payload = %v, want ErrIdentityConflict", err)
	}
	actual, err = os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(actual) != "external-change" {
		t.Fatalf("conflicting replay changed authority data: file=%q", actual)
	}
}

func commitMutationAndExitAuthorityProcess() error {
	root, state := os.Getenv(authorityRestartRootEnv), os.Getenv(authorityRestartStateEnv)
	if root == "" || state == "" {
		return errors.New("authority restart helper is missing root/state")
	}
	encoded := os.Getenv(authorityRestartRequestEnv)
	requestJSON, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return fmt.Errorf("decode mutation request: %w", err)
	}
	var request p.MutationRequest
	if err = json.Unmarshal(requestJSON, &request); err != nil {
		return fmt.Errorf("unmarshal mutation request: %w", err)
	}
	mutator, err := NewMutator(context.Background(), root, state, "authority-restart-test")
	if err != nil {
		return fmt.Errorf("open authority: %w", err)
	}
	// Do not defer Close: this child deliberately exits after the durable
	// commit to model a process crash after the response has been lost.
	result, err := mutator.Execute(context.Background(), request)
	if err != nil || result.ID != request.ID || result.State != "committed" || result.Written != len(request.Data) {
		return fmt.Errorf("authority mutation = (%+v, %v), want committed receipt", result, err)
	}
	actual, err := os.ReadFile(filepath.Join(root, request.Path))
	if err != nil {
		return fmt.Errorf("read committed file: %w", err)
	}
	if string(actual) != string(request.Data) {
		return fmt.Errorf("committed file = %q, want %q", actual, request.Data)
	}
	return nil
}
