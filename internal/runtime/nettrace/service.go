package nettrace

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type inFlightEntry struct {
	id         string
	meta       Meta
	method     string
	targetHost string
	startedAt  time.Time
	txBytes    atomic.Int64
	rxBytes    atomic.Int64
	uploadEnd  atomic.Int64 // UnixNano when upload finished
	ttfbMS     atomic.Int64
}

// Service coordinates in-flight tracking, durable SQLite trace logging, live
// sing-box/mihomo connection sampling, and SSE broadcast.
type Service struct {
	aiHomeDir string
	store     *Store
	enricher  EgressEnricher
	logger    *log.Logger

	seq      atomic.Uint64
	activeMu sync.RWMutex
	active   map[string]*inFlightEntry

	subMu sync.Mutex
	subs  map[chan LiveEvent]struct{}

	poolMu       sync.Mutex
	poolLastAt   time.Time
	poolPrevMap  map[string]poolSample
	poolLastView []PoolConnectionView
	poolUpBps    int64
	poolDownBps  int64
	poolUpTot    int64
	poolDownTot  int64
}

type poolSample struct {
	upload   int64
	download int64
	at       time.Time
}

// NewService constructs a Service backed by network_traffic_traces in dbPath.
func NewService(ctx context.Context, aiHomeDir, dbPath string, enricher EgressEnricher, logger *log.Logger) (*Service, error) {
	svc := &Service{
		aiHomeDir:   aiHomeDir,
		enricher:    enricher,
		logger:      logger,
		active:      make(map[string]*inFlightEntry),
		subs:        make(map[chan LiveEvent]struct{}),
		poolPrevMap: make(map[string]poolSample),
	}
	store, err := OpenStore(ctx, dbPath, logger, func(rec TraceRecord) {
		svc.broadcast(LiveEvent{Type: "trace", AtMS: rec.TimestampMS, Record: &rec})
	})
	if err != nil {
		return nil, err
	}
	svc.store = store
	return svc, nil
}

// Close flushes pending trace records and closes the SQLite handle.
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.subMu.Lock()
	for ch := range s.subs {
		close(ch)
		delete(s.subs, ch)
	}
	s.subMu.Unlock()
	if s.store != nil {
		return s.store.Close()
	}
	return nil
}

// SetEnricher updates the egress enricher (used when egressManager is constructed after nettrace).
func (s *Service) SetEnricher(enricher EgressEnricher) {
	if s == nil {
		return
	}
	s.activeMu.Lock()
	s.enricher = enricher
	s.activeMu.Unlock()
}

func (s *Service) currentEnricher() EgressEnricher {
	if s == nil {
		return nil
	}
	s.activeMu.RLock()
	e := s.enricher
	s.activeMu.RUnlock()
	return e
}

// Subscribe returns a live SSE event channel and unsubscribe function.
func (s *Service) Subscribe() (<-chan LiveEvent, func()) {
	ch := make(chan LiveEvent, 128)
	if s == nil {
		close(ch)
		return ch, func() {}
	}
	s.subMu.Lock()
	s.subs[ch] = struct{}{}
	s.subMu.Unlock()
	return ch, func() {
		s.subMu.Lock()
		if _, ok := s.subs[ch]; ok {
			delete(s.subs, ch)
			close(ch)
		}
		s.subMu.Unlock()
	}
}

func (s *Service) broadcast(evt LiveEvent) {
	s.subMu.Lock()
	for ch := range s.subs {
		select {
		case ch <- evt:
		default:
		}
	}
	s.subMu.Unlock()
}

func (s *Service) startInFlight(meta Meta, method, targetHost string, startedAt time.Time) *inFlightEntry {
	id := fmt.Sprintf("inf-%d", s.seq.Add(1))
	entry := &inFlightEntry{
		id:         id,
		meta:       meta,
		method:     method,
		targetHost: targetHost,
		startedAt:  startedAt,
	}
	s.activeMu.Lock()
	s.active[id] = entry
	s.activeMu.Unlock()
	return entry
}

func (s *Service) finishInFlight(entry *inFlightEntry) {
	if entry == nil {
		return
	}
	s.activeMu.Lock()
	delete(s.active, entry.id)
	s.activeMu.Unlock()
}

// RecordDirect persists a pre-built trace record (CLI launches, WS turns, probes).
func (s *Service) RecordDirect(rec TraceRecord) {
	if s == nil || s.store == nil {
		return
	}
	if rec.TimestampMS <= 0 {
		rec.TimestampMS = time.Now().UnixMilli()
	}
	s.store.Enqueue(rec)
}

// Query returns historical network traces and summary metrics.
func (s *Service) Query(ctx context.Context, filter QueryFilter) (QueryResult, error) {
	if s == nil || s.store == nil {
		return QueryResult{Items: []TraceRecord{}, Summary: Summary{ByCategory: []CategoryCount{}, ByEgressMode: []CategoryCount{}}}, nil
	}
	return s.store.Query(ctx, filter)
}

// Live returns current in-flight server requests plus live sing-box/mihomo pool connections.
func (s *Service) Live(ctx context.Context) LiveSnapshot {
	now := time.Now()
	snap := LiveSnapshot{
		GeneratedAtMS:   now.UnixMilli(),
		InFlight:        []InFlightView{},
		PoolConnections: []PoolConnectionView{},
	}
	if s == nil {
		return snap
	}
	if enricher := s.currentEnricher(); enricher != nil {
		snap.Host = enricher.HostNetworkSummary(ctx)
	}
	s.activeMu.RLock()
	for _, e := range s.active {
		elapsedMS := max(int64(1), now.Sub(e.startedAt).Milliseconds())
		tx := e.txBytes.Load()
		rx := e.rxBytes.Load()
		txDurMS := elapsedMS
		if upEnd := e.uploadEnd.Load(); upEnd > 0 {
			txDurMS = max(int64(1), time.Unix(0, upEnd).Sub(e.startedAt).Milliseconds())
		}
		snap.InFlight = append(snap.InFlight, InFlightView{
			ID:             e.id,
			RequestID:      e.meta.RequestID,
			Category:       e.meta.Category,
			Provider:       e.meta.Provider,
			AccountRef:     e.meta.AccountRef,
			SessionID:      e.meta.SessionID,
			Model:          e.meta.Model,
			Method:         e.method,
			TargetHost:     e.targetHost,
			Endpoint:       e.meta.Endpoint,
			Transport:      e.meta.Transport,
			EgressMode:     e.meta.EgressMode,
			EgressProxy:    RedactProxyURL(e.meta.EgressProxy),
			EgressNodeID:   e.meta.EgressNodeID,
			EgressNodeName: e.meta.EgressNodeName,
			EgressExitIP:   e.meta.EgressExitIP,
			EgressRegion:   e.meta.EgressRegion,
			HostRouteHint:  e.meta.HostRouteHint,
			StartedAtMS:    e.startedAt.UnixMilli(),
			ElapsedMS:      elapsedMS,
			TTFBMs:         e.ttfbMS.Load(),
			TxBytes:        tx,
			RxBytes:        rx,
			TxBps:          bytesPerSecond(tx, txDurMS),
			RxBps:          bytesPerSecond(rx, elapsedMS),
		})
	}
	s.activeMu.RUnlock()
	sort.Slice(snap.InFlight, func(i, j int) bool {
		return snap.InFlight[i].StartedAtMS > snap.InFlight[j].StartedAtMS
	})

	conns, upBps, downBps, upTot, downTot := s.samplePoolConnections(ctx)
	snap.PoolConnections = conns
	snap.Host.UploadBps = upBps
	snap.Host.DownloadBps = downBps
	snap.Host.UploadTotal = upTot
	snap.Host.DownloadTotal = downTot
	return snap
}

// WrapRoundTripper instruments base without changing its proxy or timeout semantics.
func (s *Service) WrapRoundTripper(base http.RoundTripper, defaultMeta Meta) http.RoundTripper {
	if s == nil {
		return base
	}
	if base == nil {
		base = http.DefaultTransport
	}
	return &observedRoundTripper{
		service:     s,
		base:        base,
		defaultMeta: defaultMeta,
	}
}

// ObserveWS records one WebSocket turn or failed dial with TX/RX bytes and speed.
func (s *Service) ObserveWS(ctx context.Context, meta Meta, targetHost string, startedAt time.Time, ttfbMS, txBytes, rxBytes int64, err error) {
	if s == nil {
		return
	}
	resolved := s.resolveMeta(ctx, meta, "")
	if resolved.Transport == "" {
		resolved.Transport = "websocket"
	}
	if resolved.Category == "" {
		resolved.Category = CategoryRelay
	}
	now := time.Now()
	if startedAt.IsZero() {
		startedAt = now
	}
	durMS := max(int64(1), now.Sub(startedAt).Milliseconds())
	rec := TraceRecord{
		TimestampMS:    now.UnixMilli(),
		StartedAtMS:    startedAt.UnixMilli(),
		RequestID:      resolved.RequestID,
		Category:       resolved.Category,
		Provider:       resolved.Provider,
		AccountRef:     resolved.AccountRef,
		SessionID:      resolved.SessionID,
		Model:          resolved.Model,
		Method:         "WS",
		TargetHost:     targetHost,
		Endpoint:       resolved.Endpoint,
		Transport:      resolved.Transport,
		EgressMode:     resolved.EgressMode,
		EgressProxy:    resolved.EgressProxy,
		EgressNodeID:   resolved.EgressNodeID,
		EgressNodeName: resolved.EgressNodeName,
		EgressExitIP:   resolved.EgressExitIP,
		EgressRegion:   resolved.EgressRegion,
		HostRouteHint:  resolved.HostRouteHint,
		DurationMS:     durMS,
		TTFBMs:         ttfbMS,
		TxBytes:        txBytes,
		RxBytes:        rxBytes,
		TxBps:          bytesPerSecond(txBytes, durMS),
		RxBps:          bytesPerSecond(rxBytes, durMS),
	}
	if err != nil {
		rec.ErrorCode = classifyErrorCode(err)
		rec.ErrorDetail = err.Error()
		rec.StatusCode = 0
	} else {
		rec.StatusCode = 101
	}
	s.RecordDirect(rec)
}

func bytesPerSecond(bytes, ms int64) int64 {
	if bytes <= 0 {
		return 0
	}
	if ms < 1 {
		ms = 1
	}
	return bytes * 1000 / ms
}
