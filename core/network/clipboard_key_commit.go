package network

// ClipboardKeyCommitState is local durable progress, not a distributed atomic
// transaction. Prepared and Committed fence active-key reads. Confirmed means
// this endpoint verified a fresh proof that its peer committed the same key.
type ClipboardKeyCommitState uint8

const (
	ClipboardKeyPrepared        ClipboardKeyCommitState = 1
	ClipboardKeyCommitted       ClipboardKeyCommitState = 2
	ClipboardKeyCommitConfirmed ClipboardKeyCommitState = 3
)

// ClipboardKeyCommit includes secret material only for the authenticated
// recovery protocol. Callers must clear Stage.Secret and never log this value.
type ClipboardKeyCommit struct {
	Stage ClipboardKeyStage
	State ClipboardKeyCommitState
}
