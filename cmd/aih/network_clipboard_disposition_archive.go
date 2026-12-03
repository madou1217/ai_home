package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

func runClipboardMetadataArchive(ctx context.Context, args []string, r commandRuntime) error {
	if len(args) != 1 {
		return errInvalidCommand
	}
	path, found := r.lookupEnv("AIH_NETWORK_WITNESS_DIR")
	if !found || !filepath.IsAbs(path) {
		return wire.ErrBackupWitness
	}
	home, err := resolveAIHomeDir(r)
	if err != nil {
		return err
	}
	store, err := openNetworkStore(ctx, filepath.Join(home, "network-fabric"), r)
	if err != nil {
		return err
	}
	var result any
	switch args[0] {
	case "disposition-archive-status":
		result, err = store.DispositionArchiveStatus(ctx)
	case "disposition-archive":
		result, err = store.ArchiveClipboardDispositions(ctx)
	case "exchange-archive-status":
		result, err = store.ExchangeArchiveStatus(ctx)
	case "exchange-archive":
		result, err = store.ArchiveClipboardExchanges(ctx)
	case "confirmed-archive-status":
		result, err = store.ConfirmedArchiveStatus(ctx)
	case "confirmed-archive":
		result, err = store.ArchiveClipboardConfirmedHistory(ctx)
	case "receipt-archive-status":
		result, err = store.ReceiptArchiveStatus(ctx)
	case "receipt-archive":
		result, err = store.ArchiveClipboardReceipts(ctx)
	case "outbox-archive-status":
		result, err = store.OutboxArchiveStatus(ctx)
	case "outbox-archive":
		result, err = store.ArchiveClipboardOutbox(ctx)
	default:
		err = errInvalidCommand
	}
	// Do not report success until the independent witness clean close is
	// durable. An interrupted maintenance transaction is never auto-recovered.
	if err = errors.Join(err, store.Close()); err != nil {
		return err
	}
	return json.NewEncoder(r.stdout).Encode(result)
}
