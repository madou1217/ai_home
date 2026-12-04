package remoteworkspace

import (
	"context"
	"testing"
	"time"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func TestWatchSubscriptionRedeliversUntilAcknowledged(t *testing.T) {
	scope := WatchScope{WorkspaceID: "workspace-1", RootIdentity: "root-identity"}
	calls := 0
	var requests []p.MountWatchRequest
	poll := func(_ context.Context, req p.MountWatchRequest) (p.MountWatchResult, error) {
		calls++
		requests = append(requests, req)
		if calls == 1 {
			return p.MountWatchResult{Source: p.WatchSourceDarwin, Generation: "generation-1", Sequence: 0, Reset: true, ResetReason: "generation_changed"}, nil
		}
		if calls == 2 {
			return p.MountWatchResult{
				Source: p.WatchSourceDarwin, Generation: "generation-1", Sequence: 1,
				Events: []p.MountWatchEvent{{Sequence: 1, Path: "note.txt", Kind: "write", Kinds: []string{"write"}}},
			}, nil
		}
		return p.MountWatchResult{Source: p.WatchSourceDarwin, Generation: "generation-1", Sequence: req.After}, nil
	}
	subscription, err := newWatchSubscription(context.Background(), scope, nil, p.WatchSourceDarwin, poll, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer subscription.Close()

	reset, err := subscription.Next(context.Background(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !reset.Result.Reset {
		t.Fatalf("first delivery must establish a generation: %+v", reset.Result)
	}
	if _, err := subscription.Acknowledge(reset, true); err != nil {
		t.Fatalf("acknowledge completed initial rescan: %v", err)
	}

	first, err := subscription.Next(context.Background(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	first.Result.Events[0].Path = "consumer-mutated-copy"
	second, err := subscription.Next(context.Background(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("pending delivery must be replayed without read-ahead; poll calls=%d", calls)
	}
	if first.receipt != second.receipt || second.Result.Events[0].Path != "note.txt" {
		t.Fatalf("redelivery must retain the immutable pending receipt: first=%+v second=%+v", first, second)
	}
	if _, err := subscription.Acknowledge(first, false); err != nil {
		t.Fatalf("acknowledge applied event batch: %v", err)
	}
	if _, err := subscription.Acknowledge(second, false); err == nil {
		t.Fatal("the same delivery must not be acknowledged twice")
	}
	if got := subscription.Cursor(); got.Sequence != 1 || got.Generation != "generation-1" {
		t.Fatalf("acknowledged cursor did not advance: %+v", got)
	}
	if _, err := subscription.Next(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	if calls != 3 || requests[1].After != 0 || requests[1].Generation != "generation-1" || requests[2].After != 1 {
		t.Fatalf("next poll must start from the last acknowledged cursor: calls=%d requests=%+v", calls, requests)
	}
}

func TestWatchSubscriptionRequiresExplicitResetHandling(t *testing.T) {
	scope := WatchScope{WorkspaceID: "workspace-1", RootIdentity: "root-identity"}
	poll := func(_ context.Context, _ p.MountWatchRequest) (p.MountWatchResult, error) {
		return p.MountWatchResult{Source: p.WatchSourceLinuxInotify, Generation: "generation-2", Sequence: 9, Reset: true, ResetReason: "generation_changed"}, nil
	}
	subscription, err := newWatchSubscription(context.Background(), scope, nil, p.WatchSourceLinuxInotify, poll, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer subscription.Close()
	delivery, err := subscription.Next(context.Background(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !delivery.Result.Reset || delivery.Result.ResetReason != "generation_changed" {
		t.Fatalf("expected reset delivery: %+v", delivery.Result)
	}
	before := subscription.Cursor()
	if _, err := subscription.Acknowledge(delivery, false); err == nil {
		t.Fatal("reset must not be acknowledged before invalidation/rescan completes")
	}
	if got := subscription.Cursor(); got != before {
		t.Fatalf("unhandled reset advanced cursor: before=%+v after=%+v", before, got)
	}
	if _, err := subscription.Acknowledge(delivery, true); err != nil {
		t.Fatalf("acknowledge completed reset handling: %v", err)
	}
	if got := subscription.Cursor(); got.Generation != "generation-2" || got.Sequence != 9 {
		t.Fatalf("handled reset did not establish new cursor: %+v", got)
	}
}

func TestWatchSubscriptionRejectsForeignReceiptAndScope(t *testing.T) {
	scope := WatchScope{WorkspaceID: "workspace-1", RootIdentity: "root-identity"}
	poll := func(_ context.Context, _ p.MountWatchRequest) (p.MountWatchResult, error) {
		return p.MountWatchResult{Source: p.WatchSourceDarwin, Generation: "generation-1", Sequence: 0, Reset: true, ResetReason: "generation_changed"}, nil
	}
	one, err := newWatchSubscription(context.Background(), scope, nil, p.WatchSourceDarwin, poll, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer one.Close()
	two, err := newWatchSubscription(context.Background(), scope, nil, p.WatchSourceDarwin, poll, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer two.Close()
	delivery, err := one.Next(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := two.Acknowledge(delivery, true); err == nil {
		t.Fatal("another subscription must not acknowledge this delivery")
	}
	foreign := WatchCursor{Scope: WatchScope{WorkspaceID: "workspace-2", RootIdentity: "root-identity"}, Source: p.WatchSourceDarwin, Generation: "generation-1", Sequence: 3}
	if _, err := newWatchSubscription(context.Background(), scope, &foreign, p.WatchSourceDarwin, poll, nil); err == nil {
		t.Fatal("resume cursor from another workspace must be rejected")
	}
}
