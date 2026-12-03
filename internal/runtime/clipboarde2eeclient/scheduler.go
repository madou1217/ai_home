package clipboarde2eeclient

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"time"

	app "github.com/madou1217/ai_home/application/clipboarde2ee"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

var (
	ErrSchedulerClosed   = errors.New("clipboard_e2ee_scheduler_closed")
	ErrSchedulerRunning  = errors.New("clipboard_e2ee_scheduler_running")
	ErrSchedulerCapacity = errors.New("clipboard_e2ee_scheduler_capacity")
	ErrSchedulerPolicy   = errors.New("clipboard_e2ee_scheduler_policy")
)

type PullPolicy struct {
	Interval       time.Duration
	MinInterval    time.Duration
	RetryBase      time.Duration
	RetryMax       time.Duration
	AttemptTimeout time.Duration
	MaxFailures    int
}

func DefaultPullPolicy() PullPolicy {
	return PullPolicy{Interval: 15 * time.Second, MinInterval: time.Second, RetryBase: 2 * time.Second, RetryMax: 2 * time.Minute, AttemptTimeout: 35 * time.Second, MaxFailures: 8}
}
func (p PullPolicy) valid() bool {
	return p.MinInterval >= 250*time.Millisecond && p.Interval >= time.Second && p.Interval >= p.MinInterval && p.Interval <= 10*time.Minute &&
		p.RetryBase >= time.Second && p.RetryBase >= p.MinInterval && p.RetryMax >= p.RetryBase && p.RetryMax <= 10*time.Minute &&
		p.AttemptTimeout >= time.Second && p.AttemptTimeout <= time.Minute && p.MaxFailures >= 1 && p.MaxFailures <= 12
}

type PullState string

const (
	PullPolling PullState = "polling"
	PullIdle    PullState = "idle"
	PullBackoff PullState = "backoff"
	PullBlocked PullState = "blocked"
	PullStopped PullState = "stopped"
)

type PullStatus struct {
	Issuer                                network.NodeID
	State                                 PullState
	Cursor                                int64
	Imported, Duplicates                  uint64
	Attempts                              uint64
	Failures                              int
	Reason                                string
	LastAttempt, LastSuccess, NextAttempt time.Time
}
type pullRun struct {
	receiver *app.Receiver
	policy   PullPolicy
	cancel   context.CancelFunc
	done     chan struct{}
	trigger  chan struct{}
	status   PullStatus
	active   bool
}

// PullSupervisor belongs to one local device composition. Start is explicit;
// New does not launch a task. A supervisor owns at most one active run per
// issuer, with bounded fan-out. Distinct supervisors are not a distributed
// lease; the inbox store's durable CAS still protects concurrent imports.
// No clipboard capture, outbound upload, legacy fallback, or OS paste.
type PullSupervisor struct {
	local  network.NodeID
	mu     sync.Mutex
	closed bool
	runs   map[network.NodeID]*pullRun
}

const maxPullIssuers = 16

func NewPullSupervisor(local network.NodeID) (*PullSupervisor, error) {
	if !network.ValidNodeID(local) {
		return nil, network.ErrIdentity
	}
	return &PullSupervisor{local: local, runs: make(map[network.NodeID]*pullRun)}, nil
}
func (s *PullSupervisor) Start(parent context.Context, r *app.Receiver, p PullPolicy) error {
	if r == nil || r.Local() != s.local || !network.ValidNodeID(r.Issuer()) || r.Issuer() == s.local {
		return network.ErrIdentity
	}
	if !p.valid() {
		return ErrSchedulerPolicy
	}
	if err := parent.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSchedulerClosed
	}
	issuer := r.Issuer()
	prev := s.runs[issuer]
	if prev != nil && prev.active {
		return ErrSchedulerRunning
	}
	if prev == nil && len(s.runs) >= maxPullIssuers {
		return ErrSchedulerCapacity
	}
	ctx, cancel := context.WithCancel(parent)
	run := &pullRun{receiver: r, policy: p, cancel: cancel, done: make(chan struct{}), trigger: make(chan struct{}, 1), active: true, status: PullStatus{Issuer: issuer, State: PullPolling}}
	s.runs[issuer] = run
	go s.loop(ctx, run)
	return nil
}

func (s *PullSupervisor) Status(issuer network.NodeID) (PullStatus, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[issuer]
	if r == nil {
		return PullStatus{}, false
	}
	return r.status, true
}

// Wait observes the run that is current at invocation. Unlike Close, it
// does not cancel it. A canceled wait does not prove the run has stopped.
func (s *PullSupervisor) Wait(ctx context.Context, issuer network.NodeID) (PullStatus, error) {
	s.mu.Lock()
	r := s.runs[issuer]
	s.mu.Unlock()
	if r == nil {
		return PullStatus{}, network.ErrPath
	}
	select {
	case <-ctx.Done():
		return PullStatus{}, ctx.Err()
	case <-r.done:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return r.status, nil
}

// Trigger expedites only an idle poll. It cannot bypass the minimum poll
// interval, a retry deadline, an active attempt or a blocked state.
func (s *PullSupervisor) Trigger(issuer network.NodeID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runs[issuer]
	if s.closed || r == nil || !r.active || r.status.State != PullIdle {
		return false
	}
	select {
	case r.trigger <- struct{}{}:
		return true
	default:
		return false
	}
}

// Stop cancels the current run and joins it. Context bounds the caller's
// wait, not the run's dependency lifetime. Do not close the receiver's
// store or transport until Stop/Close successfully returns.
func (s *PullSupervisor) Stop(ctx context.Context, issuer network.NodeID) error {
	s.mu.Lock()
	r := s.runs[issuer]
	if r == nil || !r.active {
		s.mu.Unlock()
		return nil
	}
	r.cancel()
	done := r.done
	s.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *PullSupervisor) Close(ctx context.Context) error {
	s.mu.Lock()
	s.closed = true
	var done []<-chan struct{}
	for _, r := range s.runs {
		if r.active {
			r.cancel()
			done = append(done, r.done)
		}
	}
	s.mu.Unlock()
	for _, d := range done {
		select {
		case <-d:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (s *PullSupervisor) loop(ctx context.Context, r *pullRun) {
	defer func() {
		r.cancel()
		s.mu.Lock()
		if r.status.State != PullBlocked {
			r.status.State = PullStopped
			r.status.Reason = ""
		}
		r.status.NextAttempt = time.Time{}
		r.active = false
		close(r.done)
		s.mu.Unlock()
	}()
	failures := 0
	for ctx.Err() == nil {
		s.mu.Lock()
		r.status.State = PullPolling
		// Clear a trigger that raced the transition out of idle.
		select {
		case <-r.trigger:
		default:
		}
		r.status.NextAttempt = time.Time{}
		r.status.Attempts++
		r.status.LastAttempt = time.Now()
		s.mu.Unlock()
		attempt, cancel := context.WithTimeout(ctx, r.policy.AttemptTimeout)
		result, err := r.receiver.PullOnce(attempt)
		if e := attempt.Err(); e != nil && err == nil {
			err = e
		}
		cancel()
		now := time.Now()
		s.mu.Lock()
		// A failed progress lookup returns zero. Never regress observed progress
		// on a subsequent error; durable store remains authoritative on restart.
		if result.Cursor > r.status.Cursor {
			r.status.Cursor = result.Cursor
		}
		r.status.Imported += uint64(result.Imported)
		r.status.Duplicates += uint64(result.Duplicates)
		if ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		delay := r.policy.Interval
		if err == nil {
			failures = 0
			r.status.Failures = 0
			r.status.Reason = ""
			r.status.LastSuccess = now
			r.status.State = PullIdle
			if result.Imported+result.Duplicates >= wire.MaxPageItems {
				delay = r.policy.MinInterval
			}
		} else {
			failures++
			r.status.Failures = failures
			reason, retry := classifyPullError(err)
			r.status.Reason = reason
			if !retry || failures >= r.policy.MaxFailures {
				if retry {
					r.status.Reason = "retry_exhausted"
				}
				r.status.State = PullBlocked
				s.mu.Unlock()
				return
			}
			delay = retryDelay(r.policy, failures)
			r.status.State = PullBackoff
		}
		r.status.NextAttempt = now.Add(delay)
		idle := r.status.State == PullIdle
		s.mu.Unlock()
		if !waitPull(ctx, r.trigger, delay, r.policy.MinInterval, idle) {
			return
		}
	}
}
func retryDelay(p PullPolicy, failures int) time.Duration {
	d := p.RetryBase
	for i := 1; i < failures && d < p.RetryMax; i++ {
		if d > p.RetryMax/2 {
			d = p.RetryMax
		} else {
			d *= 2
		}
	}
	// Positive jitter (bounded by max) never shortens the configured floor.
	extra := d / 4
	if room := p.RetryMax - d; extra > room {
		extra = room
	}
	if extra > 0 {
		d += time.Duration(rand.Int64N(int64(extra) + 1))
	}
	return d
}
func waitPull(ctx context.Context, trigger <-chan struct{}, delay, minDelay time.Duration, idle bool) bool {
	start := time.Now()
	timer := time.NewTimer(delay)
	defer timer.Stop()
	if !idle {
		trigger = nil
	}
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
	case <-trigger:
		// The trigger only expedites the normal wait, not the minimum.
		if remaining := minDelay - time.Since(start); remaining > 0 {
			t := time.NewTimer(remaining)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return false
			case <-t.C:
			}
		}
	}
	// Discard any additional coalesced trigger, never carry a request into
	// an active attempt or subsequent retry period.
	if trigger != nil {
		select {
		case <-trigger:
		default:
		}
	}
	return ctx.Err() == nil
}
func classifyPullError(err error) (string, bool) {
	phase := app.PhaseOf(err)
	// Import errors are fail-closed, even when a local DB fault might be
	// transient. Explicit restart after inspection preserves page order.
	if phase == app.ReceiveImport {
		return "import_blocked", false
	}
	if errors.Is(err, network.ErrIdentity) || errors.Is(err, network.ErrEncryption) || errors.Is(err, network.ErrTrust) || errors.Is(err, network.ErrRevoked) || errors.Is(err, network.ErrService) || errors.Is(err, network.ErrEpoch) || errors.Is(err, network.ErrUnsafeEndpoint) || errors.Is(err, network.ErrClipboardServiceToken) || errors.Is(err, network.ErrEgress) || errors.Is(err, network.ErrPathMode) || errors.Is(err, network.ErrPath) || errors.Is(err, network.ErrEvidence) {
		return "authorization_blocked", false
	}
	if errors.Is(err, wire.ErrEnvelope) || errors.Is(err, wire.ErrInboxCursor) || errors.Is(err, wire.ErrInboxReplay) || errors.Is(err, wire.ErrInboxCapacity) {
		return "data_blocked", false
	}
	var status StatusError
	if errors.As(err, &status) {
		if status.Code == 408 || status.Code == 429 || status.Code >= 500 && status.Code <= 599 {
			return "http_retry", true
		}
		return "http_blocked", false
	}
	if phase == app.ReceiveFetch && (errors.Is(err, ErrTransport) || errors.Is(err, context.DeadlineExceeded)) {
		return "transport_retry", true
	}
	return "local_blocked", false
}
