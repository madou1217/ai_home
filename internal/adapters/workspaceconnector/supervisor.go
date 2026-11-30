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
	if config.EnableRemotePTY {
		config.ptyLifetime = newPTYPlane(config.RequireRemoteExecSandbox)
		defer config.ptyLifetime.Close()
	}
	minDelay, maxDelay := options.MinBackoff, options.MaxBackoff
	if minDelay <= 0 {
		minDelay = 250 * time.Millisecond
	}
	if maxDelay < minDelay {
		maxDelay = 10 * time.Second
	}
	delay := minDelay
	established := config.WorkspaceID != ""
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		c, err := Dial(ctx, config)
		if err == nil {
			sess := c.Session()
			config.Token, config.WorkspaceID, config.ConnectorID = sess.SessionToken, sess.WorkspaceID, sess.ConnectorID
			established = true
			delay = minDelay
			if options.OnReady != nil {
				options.OnReady(sess)
			}
			err = c.Serve(ctx)
			c.Close()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if options.NoReconnect || !established || errors.Is(err, errWriteAuthorityChanged) || p.IsPermanent(p.ErrorCode(err)) {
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
		delay *= 2
		if delay > maxDelay {
			delay = maxDelay
		}
	}
}
