package networkfabric

import (
	"context"
	"errors"
	"net/netip"
	"sort"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

const (
	// HappyEyeballsStagger follows RFC 8305 connection attempt delay (250ms).
	HappyEyeballsStagger = 250 * time.Millisecond
	// HappyEyeballsMaxConcurrent bounds simultaneous dial attempts per call.
	HappyEyeballsMaxConcurrent = 3

	pathScoreWindowSize = 20
	pathScoreEWMAAlpha  = 0.25
)

// PathScore summarizes sliding-window empirical performance for one path.
// Ranking uses actual EWMA RTT, loss/failure rate, rolling success rate, and
// mode preference — never hardcoding IPv6 over broken or slower IPv6.
type PathScore struct {
	PathID           network.PathID `json:"pathId"`
	Mode             network.Mode   `json:"mode"`
	EWMARTT          time.Duration  `json:"ewmaRtt"`
	LossRate         float64        `json:"lossRate"`
	SuccessRate      float64        `json:"successRate"`
	Samples          int            `json:"samples"`
	ConsecutiveFails int            `json:"consecutiveFails"`
	LastSuccess      time.Time      `json:"lastSuccess,omitempty"`
	LastFailure      time.Time      `json:"lastFailure,omitempty"`
	Composite        float64        `json:"composite"`
}

type pathScoreWindow struct {
	mode             network.Mode
	ewmaRTT          time.Duration
	outcomes         []bool // ring buffer up to pathScoreWindowSize
	consecutiveFails int
	lastSuccess      time.Time
	lastFailure      time.Time
}

// PathScorer tracks sliding-window reachability and latency metrics across paths.
type PathScorer struct {
	mu      sync.RWMutex
	windows map[network.PathID]*pathScoreWindow
}

// NewPathScorer creates a new sliding-window path scorer.
func NewPathScorer() *PathScorer {
	return &PathScorer{windows: make(map[network.PathID]*pathScoreWindow)}
}

// RecordSuccess updates the path's EWMA RTT and rolling success window.
func (s *PathScorer) RecordSuccess(id network.PathID, mode network.Mode, rtt time.Duration) {
	if s == nil || id == "" {
		return
	}
	if rtt < 0 {
		rtt = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.entryLocked(id, mode)
	if w.ewmaRTT == 0 {
		w.ewmaRTT = rtt
	} else {
		w.ewmaRTT = time.Duration((1-pathScoreEWMAAlpha)*float64(w.ewmaRTT) + pathScoreEWMAAlpha*float64(rtt))
	}
	w.consecutiveFails = 0
	w.lastSuccess = time.Now().UTC()
	appendOutcome(w, true)
}

// RecordFailure records a transport-level failure in the sliding window.
func (s *PathScorer) RecordFailure(id network.PathID, mode network.Mode) {
	if s == nil || id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.entryLocked(id, mode)
	w.consecutiveFails++
	w.lastFailure = time.Now().UTC()
	appendOutcome(w, false)
}

// Score returns the current sliding-window score snapshot for id.
func (s *PathScorer) Score(id network.PathID, fallbackMode network.Mode) PathScore {
	if s == nil {
		return PathScore{PathID: id, Mode: fallbackMode, SuccessRate: 0.5, Composite: modeBaseScore(fallbackMode)}
	}
	s.mu.RLock()
	w, ok := s.windows[id]
	if !ok {
		s.mu.RUnlock()
		return PathScore{
			PathID:      id,
			Mode:        fallbackMode,
			SuccessRate: 0.5,
			Composite:   modeBaseScore(fallbackMode),
		}
	}
	mode := w.mode
	if mode == "" {
		mode = fallbackMode
	}
	ewma := w.ewmaRTT
	consec := w.consecutiveFails
	lastOK := w.lastSuccess
	lastFail := w.lastFailure
	total := len(w.outcomes)
	okCount := 0
	for _, v := range w.outcomes {
		if v {
			okCount++
		}
	}
	s.mu.RUnlock()

	successRate := 0.5
	lossRate := 0.0
	if total > 0 {
		successRate = float64(okCount) / float64(total)
		lossRate = 1.0 - successRate
	}
	return PathScore{
		PathID:           id,
		Mode:             mode,
		EWMARTT:          ewma,
		LossRate:         lossRate,
		SuccessRate:      successRate,
		Samples:          total,
		ConsecutiveFails: consec,
		LastSuccess:      lastOK,
		LastFailure:      lastFail,
		Composite:        computeCompositeScore(mode, ewma, successRate, lossRate, consec),
	}
}

// OrderCandidates orders candidates by empirical PathScore and applies RFC 8305
// IPv6/IPv4 family interleaving within close score bands so neither address
// family starves when direct metrics are unavailable or comparable.
func (s *PathScorer) OrderCandidates(candidates []network.Candidate) []network.Candidate {
	if len(candidates) <= 1 {
		return append([]network.Candidate(nil), candidates...)
	}
	type ranked struct {
		c     network.Candidate
		score PathScore
		isV6  bool
	}
	items := make([]ranked, len(candidates))
	for i, c := range candidates {
		isV6 := false
		if ap, err := netip.ParseAddrPort(c.Endpoint); err == nil {
			isV6 = ap.Addr().Unmap().Is6()
		}
		items[i] = ranked{
			c:     c,
			score: s.Score(c.ID, c.Mode),
			isV6:  isV6,
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].score.Composite != items[j].score.Composite {
			return items[i].score.Composite > items[j].score.Composite
		}
		return items[i].c.ID < items[j].c.ID
	})

	// RFC 8305 style dual-stack interleaving: when the top two healthy families
	// have comparable scores (within 15 points), alternate families so broken
	// IPv6 never blocks IPv4 and vice versa.
	var v6, v4 []ranked
	for _, item := range items {
		if item.isV6 {
			v6 = append(v6, item)
		} else {
			v4 = append(v4, item)
		}
	}
	if len(v6) == 0 || len(v4) == 0 {
		out := make([]network.Candidate, len(items))
		for i, item := range items {
			out[i] = item.c
		}
		return out
	}

	out := make([]network.Candidate, 0, len(items))
	i6, i4 := 0, 0
	lastWasV6 := false
	for i6 < len(v6) && i4 < len(v4) {
		diff := v6[i6].score.Composite - v4[i4].score.Composite
		var pickV6 bool
		switch {
		case diff > 15:
			pickV6 = true
		case diff < -15:
			pickV6 = false
		default:
			// Comparable score band: interleave starting with whichever scored higher
			// (or alternating from previous pick).
			if len(out) == 0 {
				pickV6 = diff >= 0
			} else {
				pickV6 = !lastWasV6
			}
		}
		if pickV6 {
			out = append(out, v6[i6].c)
			i6++
			lastWasV6 = true
		} else {
			out = append(out, v4[i4].c)
			i4++
			lastWasV6 = false
		}
	}
	for ; i6 < len(v6); i6++ {
		out = append(out, v6[i6].c)
	}
	for ; i4 < len(v4); i4++ {
		out = append(out, v4[i4].c)
	}
	return out
}

func (s *PathScorer) entryLocked(id network.PathID, mode network.Mode) *pathScoreWindow {
	if s.windows == nil {
		s.windows = make(map[network.PathID]*pathScoreWindow)
	}
	w, ok := s.windows[id]
	if !ok {
		w = &pathScoreWindow{mode: mode}
		s.windows[id] = w
	} else if mode != "" {
		w.mode = mode
	}
	return w
}

func appendOutcome(w *pathScoreWindow, ok bool) {
	if len(w.outcomes) >= pathScoreWindowSize {
		copy(w.outcomes, w.outcomes[1:])
		w.outcomes[len(w.outcomes)-1] = ok
		return
	}
	w.outcomes = append(w.outcomes, ok)
}

func modeBaseScore(mode network.Mode) float64 {
	switch mode {
	case network.LAN, network.LANInterface:
		return 100
	case network.Direct, network.QUICEndpoint, network.QUICRendezvous:
		return 95
	case network.TCP:
		return 85
	case network.WireGuard:
		return 80
	case network.TailscaleStream:
		return 75
	case network.SSHForward:
		return 65
	case network.PeerRelay, network.DERP:
		return 40
	default:
		return 50
	}
}

func computeCompositeScore(mode network.Mode, ewma time.Duration, successRate, lossRate float64, consecFails int) float64 {
	score := modeBaseScore(mode)
	// RTT penalty: up to -40 points (capped at 400ms RTT).
	rttMs := float64(ewma) / float64(time.Millisecond)
	if rttMs > 400 {
		rttMs = 400
	}
	score -= rttMs * 0.1
	// Rolling success & loss impact.
	score += (successRate - 0.5) * 40
	score -= lossRate * 30
	// Consecutive failures demote broken paths rapidly (e.g. blackholed IPv6).
	if consecFails > 0 {
		penalty := float64(consecFails) * 25
		if penalty > 100 {
			penalty = 100
		}
		score -= penalty
	}
	return score
}

// isTerminalSecurityOrPolicyError returns true when an error must immediately
// abort multi-path failover rather than trying another candidate.
func isTerminalSecurityOrPolicyError(err error) bool {
	if err == nil {
		return false
	}
	for _, terminal := range []error{
		network.ErrIdentity,
		network.ErrTrust,
		network.ErrRevoked,
		network.ErrEpoch,
		network.ErrService,
		network.ErrEvidence,
		network.ErrEncryption,
		network.ErrEgress,
		network.ErrPathMode,
		network.ErrFakeIP,
		ErrRendezvousFakeIP,
	} {
		if errors.Is(err, terminal) {
			return true
		}
	}
	return !IsPathUnavailable(err)
}

// DialHappyEyeballs performs RFC 8305 style staggered dual-stack dialing
// (250ms stagger, max 3 concurrent attempts) over explicitly registered
// candidates. Security, trust, and policy errors abort ALL concurrent attempts
// immediately without falling back to other paths.
func DialHappyEyeballs(
	ctx context.Context,
	d *Dialer,
	scorer *PathScorer,
	req network.Request,
	ids []network.PathID,
) (*Channel, network.PathID, network.Observation, error) {
	var zeroObs network.Observation
	if d == nil || req.Path != "" || len(ids) == 0 || len(ids) > 8 {
		return nil, "", zeroObs, network.ErrPath
	}
	if req.Source != d.manager.NodeID() {
		return nil, "", zeroObs, network.ErrIdentity
	}
	if req.RequiredEgress != "" {
		return nil, "", zeroObs, network.ErrEgress
	}
	if _, err := d.manager.authorize(ctx, req.Target, req.Service); err != nil {
		return nil, "", zeroObs, err
	}

	versions, err := d.registry.Versions(ctx, ids...)
	if err != nil {
		return nil, "", zeroObs, err
	}
	versionByID := make(map[network.PathID]network.PathVersion, len(versions))
	candidates := make([]network.Candidate, 0, len(versions))
	for _, v := range versions {
		c := v.Candidate
		if c.Source != req.Source || c.Target != req.Target {
			return nil, "", zeroObs, network.ErrIdentity
		}
		if c.Service != req.Service {
			return nil, "", zeroObs, network.ErrService
		}
		if !req.AllowedModes[c.Mode] {
			return nil, "", zeroObs, network.ErrPathMode
		}
		if _, ok := d.adapters[c.Transport]; !ok {
			return nil, "", zeroObs, network.ErrPath
		}
		versionByID[c.ID] = v
		candidates = append(candidates, c)
	}

	ordered := candidates
	if scorer != nil {
		ordered = scorer.OrderCandidates(candidates)
	}

	dialCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	type attemptResult struct {
		ch      *Channel
		pathID  network.PathID
		mode    network.Mode
		obs     network.Observation
		elapsed time.Duration
		err     error
	}

	results := make(chan attemptResult, len(ordered))
	sem := make(chan struct{}, HappyEyeballsMaxConcurrent)
	var wg sync.WaitGroup

	launch := func(c network.Candidate) {
		v := versionByID[c.ID]
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-dialCtx.Done():
				results <- attemptResult{pathID: c.ID, mode: c.Mode, err: dialCtx.Err()}
				return
			}
			if e := d.registry.CheckVersions(dialCtx, versions...); e != nil {
				results <- attemptResult{pathID: c.ID, mode: c.Mode, err: network.ErrPath}
				return
			}
			attemptReq := req
			attemptReq.Path = c.ID
			start := time.Now()
			ch, obs, dialErr := d.dialPathObserved(dialCtx, attemptReq, nil, &v)
			results <- attemptResult{
				ch:      ch,
				pathID:  c.ID,
				mode:    c.Mode,
				obs:     obs,
				elapsed: time.Since(start),
				err:     dialErr,
			}
		}()
	}

	// Drain goroutine closes any late winning channels after cancellation.
	drainLosers := func(pending int) {
		go func() {
			for i := 0; i < pending; i++ {
				res := <-results
				if res.ch != nil {
					_ = res.ch.Close()
				}
			}
			wg.Wait()
		}()
	}

	launched := 0
	completed := 0
	var lastErr error

	launch(ordered[0])
	launched++

	var staggerTimer *time.Timer
	var staggerC <-chan time.Time
	resetStagger := func() {
		if launched < len(ordered) {
			if staggerTimer == nil {
				staggerTimer = time.NewTimer(HappyEyeballsStagger)
			} else {
				staggerTimer.Reset(HappyEyeballsStagger)
			}
			staggerC = staggerTimer.C
		} else {
			if staggerTimer != nil {
				staggerTimer.Stop()
			}
			staggerC = nil
		}
	}
	resetStagger()
	defer func() {
		if staggerTimer != nil {
			staggerTimer.Stop()
		}
	}()

	for completed < len(ordered) {
		select {
		case <-dialCtx.Done():
			cancel()
			drainLosers(launched - completed)
			if lastErr != nil {
				return nil, "", zeroObs, lastErr
			}
			return nil, "", zeroObs, dialCtx.Err()

		case <-staggerC:
			if launched < len(ordered) {
				launch(ordered[launched])
				launched++
			}
			resetStagger()

		case res := <-results:
			completed++
			if res.err == nil && res.ch != nil {
				if e := d.registry.CheckVersions(dialCtx, versions...); e != nil {
					_ = res.ch.Close()
					cancel()
					drainLosers(launched - completed)
					return nil, "", zeroObs, e
				}
				if scorer != nil {
					scorer.RecordSuccess(res.pathID, res.mode, res.elapsed)
				}
				cancel()
				drainLosers(launched - completed)
				return res.ch, res.pathID, res.obs, nil
			}
			if res.ch != nil {
				_ = res.ch.Close()
			}
			if res.err != nil {
				if isTerminalSecurityOrPolicyError(res.err) && ctx.Err() == nil {
					cancel()
					drainLosers(launched - completed)
					return nil, "", zeroObs, res.err
				}
				if scorer != nil {
					scorer.RecordFailure(res.pathID, res.mode)
				}
				lastErr = res.err
			}
			// A transport attempt failed immediately; accelerate next candidate.
			if launched < len(ordered) {
				if staggerTimer != nil {
					staggerTimer.Stop()
				}
				launch(ordered[launched])
				launched++
				resetStagger()
			}
		}
	}

	wg.Wait()
	if lastErr == nil {
		lastErr = network.ErrPath
	}
	return nil, "", zeroObs, lastErr
}

// DirectRecoveryConfig configures DirectRecoveryLoop while running on PeerRelay.
type DirectRecoveryConfig struct {
	Dialer            *Dialer
	Scorer            *PathScorer
	Source            network.NodeID
	Target            network.NodeID
	DirectPathIDs     []network.PathID
	AllowedModes      map[network.Mode]bool
	Interval          time.Duration // default 30s, min 5s
	ProbeTimeout      time.Duration // default 8s
	OnDirectRecovered func(pathID network.PathID, mode network.Mode, rtt time.Duration)
}

// DirectRecoveryLoop periodically probes registered direct candidates while a
// session is running over PeerRelay. Promotion back to direct occurs ONLY when
// a real authenticated Fabric mTLS handshake + 32-byte echo challenge succeeds.
// Security/trust/policy errors stop the loop immediately.
type DirectRecoveryLoop struct {
	cfg DirectRecoveryConfig
}

// NewDirectRecoveryLoop builds a DirectRecoveryLoop with safe defaults.
func NewDirectRecoveryLoop(cfg DirectRecoveryConfig) *DirectRecoveryLoop {
	if cfg.Interval < 5*time.Second {
		cfg.Interval = 30 * time.Second
	}
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = 8 * time.Second
	}
	if len(cfg.AllowedModes) == 0 {
		cfg.AllowedModes = map[network.Mode]bool{
			network.QUICEndpoint:   true,
			network.QUICRendezvous: true,
			network.LANInterface:   true,
			network.LAN:            true,
			network.Direct:         true,
			network.TCP:            true,
		}
	}
	return &DirectRecoveryLoop{cfg: cfg}
}

// Run executes periodic direct recovery probes until a direct path is verified
// and promoted, a terminal security/policy error occurs, or ctx is canceled.
func (l *DirectRecoveryLoop) Run(ctx context.Context) error {
	if l == nil || l.cfg.Dialer == nil || len(l.cfg.DirectPathIDs) == 0 {
		return network.ErrPath
	}
	ticker := time.NewTicker(l.cfg.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			probeCtx, cancel := context.WithTimeout(ctx, l.cfg.ProbeTimeout)
			req := network.Request{
				Source:       l.cfg.Source,
				Target:       l.cfg.Target,
				Service:      ProbeService,
				AllowedModes: l.cfg.AllowedModes,
			}
			ch, pathID, obs, err := DialHappyEyeballs(probeCtx, l.cfg.Dialer, l.cfg.Scorer, req, l.cfg.DirectPathIDs)
			if err != nil {
				cancel()
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if isTerminalSecurityOrPolicyError(err) {
					return err
				}
				continue
			}
			start := time.Now()
			rtt, challengeErr := finishProbe(probeCtx, ch, start)
			cancel()
			if challengeErr != nil {
				if l.cfg.Scorer != nil {
					l.cfg.Scorer.RecordFailure(pathID, obs.Mode)
				}
				if isTerminalSecurityOrPolicyError(challengeErr) {
					return challengeErr
				}
				continue
			}
			if l.cfg.Scorer != nil {
				l.cfg.Scorer.RecordSuccess(pathID, obs.Mode, rtt)
			}
			if l.cfg.OnDirectRecovered != nil {
				l.cfg.OnDirectRecovered(pathID, obs.Mode, rtt)
			}
			return nil
		}
	}
}
