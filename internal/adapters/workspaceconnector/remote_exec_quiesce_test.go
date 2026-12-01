package workspaceconnector

import (
	"context"
	"testing"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func TestRemoteExecQuiesceRejectsNewLaunchBeforeJournalAccess(t *testing.T) {
	// No journal or job manager: admission must reject before either is accessed.
	plane := &remoteExecPlane{}
	plane.quiesce()
	plane.quiesce()
	_, err := plane.Start(context.Background(), p.RemoteExecStartRequest{
		ID: "01234567-89ab-4def-8123-456789abcdef", Executable: "echo", Cwd: ".",
	})
	if err == nil {
		t.Fatal("retiring execution plane admitted a new launch")
	}
	if plane.closed {
		t.Fatal("quiescing prematurely released journal ownership")
	}
}
