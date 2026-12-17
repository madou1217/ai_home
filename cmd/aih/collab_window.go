package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/host/sessioninventory"
	"github.com/madou1217/ai_home/internal/runtime/collaboration"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

// Never serialize a SessionRow: even a live row can carry account and path metadata.
type collabWindow struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Self     bool   `json:"self"`
}

func runCollabWindow(ctx context.Context, args []string, rt commandRuntime) error {
	switch args[0] {
	case "windows", "inbox":
		if len(args) != 1 {
			return errInvalidCommand
		}
	case "ack", "status":
		if len(args) != 2 {
			return errInvalidCommand
		}
	case "send", "reply":
		if len(args) != 3 && len(args) != 4 {
			return errInvalidCommand
		}
	default:
		return errInvalidCommand
	}
	for _, arg := range args[1:] {
		if strings.TrimSpace(arg) == "" {
			return errInvalidCommand
		}
	}

	home, err := resolveAIHomeDir(rt)
	if err != nil {
		return err
	}
	own, rows, err := sessioninventory.CurrentWindow(ctx, home)
	if err != nil {
		return err
	}
	ownKey := persistent.NativeSessionKey(own)
	out := json.NewEncoder(rt.stdout)
	if args[0] == "windows" {
		items := make([]collabWindow, 0, len(rows))
		for _, row := range rows {
			key := persistent.NativeSessionKey(row)
			items = append(items, collabWindow{Key: key, Name: row.Name, Provider: row.Provider, Self: key == ownKey})
		}
		return out.Encode(items)
	}
	if args[0] == "send" {
		if err := checkCollabTarget(ctx, rows, ownKey, args[1]); err != nil {
			return err
		}
	}
	box, err := collaboration.OpenWindowMailbox(ctx, home)
	if err != nil {
		return err
	}
	defer box.Close()

	var result any
	switch args[0] {
	case "inbox":
		result, err = box.Inbox(ctx, ownKey)
	case "status":
		result, err = box.Status(ctx, ownKey, args[1])
	case "ack":
		result, err = box.Ack(ctx, ownKey, args[1])
	case "send":
		result, err = box.Send(ctx, ownKey, args[1], args[2], collabRequestID(args))
	case "reply":
		// Only a received message can authorize a reply to webui. The mailbox
		// derives the recipient and records the ACK in the same transaction.
		original, lookupErr := box.Status(ctx, ownKey, args[1])
		if lookupErr != nil {
			return lookupErr
		}
		if original.To != ownKey {
			return errors.New("can only reply to a received window message")
		}
		if original.From != "webui" {
			if err := checkCollabTarget(ctx, rows, ownKey, original.From); err != nil {
				return err
			}
		}
		result, err = box.Reply(ctx, ownKey, args[1], args[2], collabRequestID(args))
	}
	if err != nil {
		return err
	}
	return out.Encode(result)
}

func collabRequestID(args []string) string {
	if len(args) == 4 {
		return args[3]
	}
	return uuid.NewString()
}

func checkCollabTarget(ctx context.Context, rows []persistent.SessionRow, ownKey, target string) error {
	for _, row := range rows {
		if target != ownKey && target != "" && persistent.NativeSessionKey(row) == target {
			// Size rechecks this exact pane incarnation without reading the screen.
			if _, _, ok := row.Pane.Size(ctx); ok {
				return nil
			}
		}
	}
	return errors.New("recipient must be another live window; use a full key from aih collab windows")
}
