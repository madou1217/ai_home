package sshremote

import (
	"errors"
	"io"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestReconnectingPTYCloseIsIdempotent(t *testing.T) {
	t.Parallel()
	session := &ReconnectingPTY{done: make(chan struct{})}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if err := session.Wait(); err != nil {
		t.Fatalf("Wait after Close = %v", err)
	}
}

func TestReconnectingPTYCloseAfterFinishIsIdempotent(t *testing.T) {
	t.Parallel()
	session := &ReconnectingPTY{done: make(chan struct{})}
	want := errors.New("remote command completed")
	session.finish(want)
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if err := session.Wait(); !errors.Is(err, want) {
		t.Fatalf("Wait = %v, want %v", err, want)
	}
}

func TestReconnectingPTYFinishAndCloseRace(t *testing.T) {
	t.Parallel()
	for i := 0; i < 100; i++ {
		session := &ReconnectingPTY{done: make(chan struct{})}
		var group sync.WaitGroup
		group.Add(2)
		go func() {
			defer group.Done()
			session.finish(errors.New("finished"))
		}()
		go func() {
			defer group.Done()
			_ = session.Close()
		}()
		group.Wait()
		select {
		case <-session.done:
		default:
			t.Fatal("done was not closed")
		}
	}
}

func TestAmbiguousExitStatusRequiresTransportProbe(t *testing.T) {
	t.Parallel()
	if shouldReconnect(&ssh.ExitMissingError{}) || !requiresTransportProbe(&ssh.ExitMissingError{}) {
		t.Fatal("missing exit-status should be resolved by transport liveness")
	}
	if shouldReconnect(&ssh.ExitError{}) || requiresTransportProbe(&ssh.ExitError{}) {
		t.Fatal("ordinary application exit status must not reconnect")
	}
	if !shouldReconnect(io.EOF) {
		t.Fatal("EOF should trigger reconnect")
	}
	if shouldReconnect(nil) {
		t.Fatal("nil error should not trigger reconnect")
	}
}
