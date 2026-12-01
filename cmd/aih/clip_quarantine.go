package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/clipboardstore"
)

const clipQuarantineUsage = `usage: aih clip quarantine <64-lowercase-hex-digest> --offline --confirm <same-digest>
       aih clip restore    <64-lowercase-hex-digest> --offline --confirm <same-digest>

The digest must be exactly 64 lowercase hexadecimal characters and must be
repeated verbatim after --confirm.

--offline is an operator attestation that every other program and old binary
using this store has stopped, and that external references to the publication
were checked. It is not proof that no reference remains, and it does not free
disk space.`

// runClipQuarantine implements `aih clip quarantine|restore <digest> --offline
// --confirm <digest>`. It flips the publication state only; it never claims or
// performs disk-space reclamation.
func runClipQuarantine(ctx context.Context, store *clipboardstore.Store, subcommand string, args []string, runtime commandRuntime) error {
	var state string
	switch subcommand {
	case "quarantine":
		state = "quarantined"
	case "restore":
		state = "restored"
	default:
		return fmt.Errorf("clip: unknown subcommand %q (expected \"quarantine\" or \"restore\")\n\n%s", subcommand, clipQuarantineUsage)
	}

	if len(args) != 4 {
		return fmt.Errorf("clip %s: expected exactly 4 arguments <digest> --offline --confirm <same-digest>, got %d\n\n%s", subcommand, len(args), clipQuarantineUsage)
	}

	digest := args[0]
	if !clipQuarantineValidDigest(digest) {
		return fmt.Errorf("clip %s: digest must be exactly 64 lowercase hexadecimal characters, got %q\n\n%s", subcommand, digest, clipQuarantineUsage)
	}
	if args[1] != "--offline" {
		return fmt.Errorf("clip %s: second argument must be --offline, got %q\n\n%s", subcommand, args[1], clipQuarantineUsage)
	}
	if args[2] != "--confirm" {
		return fmt.Errorf("clip %s: third argument must be --confirm, got %q\n\n%s", subcommand, args[2], clipQuarantineUsage)
	}
	if args[3] != digest {
		return fmt.Errorf("clip %s: --confirm digest %q does not match target digest %q\n\n%s", subcommand, args[3], digest, clipQuarantineUsage)
	}

	var err error
	switch subcommand {
	case "quarantine":
		err = store.QuarantineStreamPublication(ctx, digest)
	case "restore":
		err = store.RestoreStreamPublication(ctx, digest)
	}
	if err != nil {
		return fmt.Errorf("clip %s %s: %w", subcommand, digest, err)
	}

	fmt.Fprintf(runtime.stdout, "digest: %s\nstate: %s\n", digest, state)
	return nil
}

// clipQuarantineValidDigest reports whether s is exactly 64 lowercase hex
// characters (a 32-byte digest in canonical lowercase form).
func clipQuarantineValidDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	if _, err := hex.DecodeString(s); err != nil {
		return false
	}
	return strings.ToLower(s) == s
}
