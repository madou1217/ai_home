package managementops

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/nativeagentrun"
)

func TestInspectRunStorageInitializedDatabase(t *testing.T) {
	ctx, tmp, _, _ := openTestEnv(t)
	home := filepath.Join(tmp, "ai_home")
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	id := "ar_0123456789abcdef0123456789abcdef"
	if err := nativeagentrun.Register(home, id, "codex", "acct_0123456789abcdef0123", now.AddDate(0, 0, -91)); err != nil {
		t.Fatal(err)
	}
	report, err := InspectRunStorage(ctx, home, 90, now)
	if err != nil {
		t.Fatal(err)
	}
	if report.Retention != "preserve_evidence" || report.Cutoff != now.AddDate(0, 0, -90).UnixMilli() || report.ObservedAt != now.UnixMilli() || report.Days != 90 || report.Registry.Valid != 1 || report.Registry.Older != 1 || report.Database.Files < 1 || len(report.Counts) != 10 {
		t.Fatalf("unexpected report: %+v", report)
	}
	seen := map[string]bool{}
	for _, c := range report.Counts {
		if seen[c.Kind] || c.Rows < 0 || c.Rows > runStorageRowLimit {
			t.Fatalf("invalid count: %+v", c)
		}
		seen[c.Kind] = true
	}
	if _, err := nativeagentrun.Lookup(home, id); err != nil {
		t.Fatalf("receipt removed: %v", err)
	}
}
