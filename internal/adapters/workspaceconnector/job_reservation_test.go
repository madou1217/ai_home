package workspaceconnector

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func reservationFixture(t *testing.T) (*remoteExecPlane, p.RemoteExecStartRequest, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	spool := filepath.Join(root, "jobs")
	if err := os.Mkdir(spool, 0700); err != nil {
		t.Fatal(err)
	}
	plane, err := newRemoteExecPlane(context.Background(), root, "test-workspace", "test-connector", "test-authority", &jobManager{stateDir: spool}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(plane.Close)
	req := p.RemoteExecStartRequest{ID: "01234567-89ab-4def-8123-456789abcdef", Executable: "echo", Cwd: "."}
	return plane, req, p.StructuredJobID(req.ID)
}

func TestReservationBeforeIntentCanBeReusedOrCancelled(t *testing.T) {
	plane, req, id := reservationFixture(t)
	stage, err := plane.jobs.reserveStructuredSpool(id)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := plane.jobs.reserveStructuredSpool(id); err != nil || again != stage {
		t.Fatalf("empty reservation reuse: %q %v", again, err)
	}
	out, err := plane.CancelLaunch(context.Background(), req)
	if err != nil || out.State != p.RemoteExecLaunchCancelled {
		t.Fatalf("cancel=%+v err=%v", out, err)
	}
	if _, err := plane.Start(context.Background(), req); err == nil {
		t.Fatal("sealed reservation replay accepted")
	}
	if count := plane.jobs.running(); count != 0 {
		t.Fatalf("reservation consumed %d live slots", count)
	}
}

func TestReservationIntentBeforeMetadataCanBeSealed(t *testing.T) {
	plane, req, id := reservationFixture(t)
	ctx := context.Background()
	stage, err := plane.jobs.reserveStructuredSpool(id)
	if err != nil {
		t.Fatal(err)
	}
	decision, err := plane.log.BeginWithEvidence(ctx, req.ID, p.OperationRemoteExecStart, req, map[string]string{"jobId": id, "spoolAdmission": reservedSpoolAdmission})
	if err != nil || !decision.Execute {
		t.Fatalf("begin=%+v %v", decision, err)
	}
	// Simulate a crash immediately after intent, before writing metadata.
	out, err := plane.CancelLaunch(ctx, req)
	if err != nil || out.State != p.RemoteExecTerminationConfirmed {
		t.Fatalf("cancel=%+v err=%v", out, err)
	}
	if _, err := os.Stat(stage); err != nil {
		t.Fatal(err)
	}
	if _, err := plane.Start(ctx, req); err == nil {
		t.Fatal("sealed intent replay accepted")
	}
	next := req
	next.ID = "11234567-89ab-4def-8123-456789abcdef"
	d, err := plane.log.Begin(ctx, next.ID, p.OperationRemoteExecStart, next)
	if err != nil || !d.Execute {
		t.Fatalf("sealed intent still blocks new work: %+v %v", d, err)
	}
	if err := plane.log.Finish(ctx, d.Ticket, journal.Rejected, map[string]string{"state": "test"}); err != nil {
		t.Fatal(err)
	}
}

func TestReservationRejectsCrossVersionOrUnexpectedEvidence(t *testing.T) {
	plane, _, id := reservationFixture(t)
	stage, err := plane.jobs.reserveStructuredSpool(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(stagedJobDir(plane.jobs.stateDir, id), 0700); err != nil {
		t.Fatal(err)
	}
	if ok, _ := plane.jobs.jobStageNeverPublished(id, reservedSpoolAdmission); ok {
		t.Fatal("conflicting v1/v2 stage accepted")
	}
	if err := os.Remove(stagedJobDir(plane.jobs.stateDir, id)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "runner.claim"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := plane.jobs.reserveStructuredSpool(id); err == nil {
		t.Fatal("nonempty reservation reused")
	}
	if ok, _ := plane.jobs.jobStageNeverPublished(id, reservedSpoolAdmission); ok {
		t.Fatal("runner evidence ignored")
	}
}

func TestReservedSpoolPublicationConsumesReservation(t *testing.T) {
	plane, req, id := reservationFixture(t)
	stage, err := plane.jobs.reserveStructuredSpool(id)
	if err != nil {
		t.Fatal(err)
	}
	meta := jobMeta{ID: id, LaunchID: req.ID, Executable: req.Executable, Cwd: plane.jobs.stateDir, CreatedAt: 1}
	dir, err := plane.jobs.publishPreparedJobSpool(meta, stage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stage); !os.IsNotExist(err) {
		t.Fatalf("reservation remains: %v", err)
	}
	got, err := readJSONMeta(filepath.Join(dir, "meta.json"))
	if err != nil || got.LaunchID != req.ID {
		t.Fatalf("published metadata=%+v %v", got, err)
	}
	if ok, _ := plane.jobs.jobStageNeverPublished(id, reservedSpoolAdmission); ok {
		t.Fatal("published spool declared unlaunched")
	}
}
