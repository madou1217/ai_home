package workspaceconnector

import (
	"context"
	"errors"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"time"
)

// SuperviseOptions governs one connector identity. OnReady runs synchronously
// after each authenticated session; it must not block. Session tokens are
// retained only in Config and the existing OnSession persistence hook.
var errSessionPersistence = errors.New("durable connector session could not be saved")

// Require two default heartbeat intervals before resetting backoff; a
// handshake that immediately flaps must not keep reconnecting at minimum delay.
const stableConnectorSession = 30 * time.Second

type SuperviseOptions struct {
	OnReady     func(Session)
	OnRetry     func(error, time.Duration)
	NoReconnect bool
	MinBackoff  time.Duration
	MaxBackoff  time.Duration
}

// Supervise owns Dial/Serve/Close and reconnects with the same enrolled
// identity. An initial enrollment is not blindly retried if Dial fails,
// because its one-time token may have been consumed. Permanent protocol
// failures terminate the supervisor instead of looping forever.
func Supervise(ctx context.Context, config Config, options SuperviseOptions) error {
	if config.ExperimentalWriteStateDir != "" {
		config.writeLifetime = &writeLifetime{}
		defer config.writeLifetime.Close()
	}
	if config.EnableRemoteWatch {
		config.watchLifetime = &watchLifetime{}
		defer config.watchLifetime.Close()
	}
	if config.EnableRemoteWatch || config.ExperimentalWriteStateDir != "" {
		config.conflictLifetime = newConflictPlane()
		defer config.conflictLifetime.ReleaseAllOpenHandles()
	}
	if config.EnableRemotePTY || config.WSLDistribution != "" {
		config.ptyLifetime = newPTYPlane(config.RequireRemoteExecSandbox)
		config.ptyLifetime.conflicts = config.conflictLifetime
		defer config.ptyLifetime.Close()
	}
	minDelay, maxDelay := options.MinBackoff, options.MaxBackoff
	if minDelay <= 0 {
		minDelay = 250 * time.Millisecond
	}
	if maxDelay <= 0 {
		maxDelay = 10 * time.Second
	}
	if maxDelay < minDelay {
		maxDelay = minDelay
	}
	delay := minDelay
	established := config.WorkspaceID != ""
	// Dial may authenticate and save a new enrollment before a local
	// initialization or readiness ACK fails. Preserve that exact saved
	// identity in memory; never retry the consumed enrollment code.
	persist := config.OnSession
	var authenticated Session
	config.OnSession = func(s Session) error {
		if persist != nil {
			if err := persist(s); err != nil {
				return err
			}
		}
		authenticated = s
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		authenticated = Session{}
		c, err := Dial(ctx, config)
		if authenticated.WorkspaceID != "" {
			config.Token, config.WorkspaceID, config.ConnectorID = authenticated.SessionToken, authenticated.WorkspaceID, authenticated.ConnectorID
			established = true
			config.EnrollmentToken = ""
			config.ResumeEnrollment = false
		}
		if err == nil {
			sess := c.Session()
			config.Token, config.WorkspaceID, config.ConnectorID = sess.SessionToken, sess.WorkspaceID, sess.ConnectorID
			established = true
			config.EnrollmentToken = ""
			config.ResumeEnrollment = false
			if options.OnReady != nil {
				options.OnReady(sess)
			}
			connectedAt := time.Now()
			err = c.Serve(ctx)
			if closeErr := c.Close(); closeErr != nil {
				// Never admit a new mount generation with an unresolved old one.
				return errors.Join(err, closeErr)
			}
			if time.Since(connectedAt) >= stableConnectorSession {
				delay = minDelay
			}
		} else if errors.Is(err, errWSLRetirementUnconfirmed) {
			// A failed Dial has no successfully returned connector to retry.
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if options.NoReconnect || (!established && config.EnrollmentToken == "") || errors.Is(err, errWriteAuthorityChanged) || errors.Is(err, errSessionPersistence) || p.IsPermanent(p.ErrorCode(err)) {
			return err
		}
		if options.OnRetry != nil {
			options.OnRetry(err, delay)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		if delay > maxDelay/2 {
			delay = maxDelay
		} else {
			delay *= 2
		}
	}
}
