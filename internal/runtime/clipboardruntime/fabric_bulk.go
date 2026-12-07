package clipboardruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	n "github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/diskspace"
	"github.com/madou1217/ai_home/internal/adapters/networkidentity"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
	"github.com/zeebo/blake3"
)

const FabricBulkService = nf.ClipboardBulkService
const DefaultBulkMaxBytes = 32 << 20
const MaxBulkBytes = 1024 << 20
const MaxSynchronousBulkBytes = 128 << 20
const bulkReceiptTimeout = 90 * time.Second
const DefaultBulkMinFreeBytes int64 = 64 << 20
const bulkChunk = 512 << 10
const bulkManifestOverhead = 8192

type bulkMember struct {
	Name string
	Size int
}
type bulkManifest struct {
	Kind    clipboard.Kind
	Members []bulkMember
	MIME    string
}
type bulkHeader struct {
	Digest       string
	Index, Total int
	ChunkSHA     string
}
type bulkReceipt struct {
	Digest   string
	Index    int
	Complete bool
	Need     bool
}
type BulkSchedule string

const (
	BulkScheduleFixed    BulkSchedule = "fixed"
	BulkScheduleAdaptive BulkSchedule = "adaptive"
	BulkScheduleFailover BulkSchedule = "adaptive-failover"
)

// Per-path measurements are completed application chunk operations, including
// connection setup, authentication, preflight, transfer and receipt. Not RTT
// or underlying physical link bandwidth.
type BulkPathStats struct {
	Chunks       int   `json:"chunks"`
	PayloadBytes int   `json:"payloadBytes"`
	ReusedChunks int   `json:"reusedChunks"`
	OperationMs  int64 `json:"operationMs"`
	Unavailable  bool  `json:"unavailable"`
}
type BulkResult struct {
	QUICIdleHeartbeats        int                        `json:"quicIdleHeartbeats"`
	QUICIdleHeartbeatFailures int                        `json:"quicIdleHeartbeatFailures"`
	WeightWindows             []BulkWeightAllocation     `json:"weightWindows,omitempty"`
	SessionIdleHeartbeats     int                        `json:"sessionIdleHeartbeats"`
	SessionHeartbeats         int                        `json:"sessionHeartbeats"`
	SessionHeartbeatMs        int64                      `json:"sessionHeartbeatMs"`
	SessionHeartbeatFailures  int                        `json:"sessionHeartbeatFailures"`
	MuxReusedConnections      int                        `json:"muxReusedConnections"`
	TCPSessions               int                        `json:"tcpSessions"`
	TCPSessionChunks          int                        `json:"tcpSessionChunks"`
	RelaySessions             int                        `json:"relaySessions"`
	RelaySessionChunks        int                        `json:"relaySessionChunks"`
	MuxConnections            int                        `json:"muxConnections"`
	MuxStreams                int                        `json:"muxStreams"`
	ReassignedChunks          int                        `json:"reassignedChunks"`
	Schedule                  BulkSchedule               `json:"schedule"`
	PathStats                 map[n.PathID]BulkPathStats `json:"pathStats"`

	Chunks       int              `json:"chunks"`
	SentBytes    int              `json:"sentBytes"`
	ReusedChunks int              `json:"reusedChunks"`
	Bytes        int              `json:"bytes"`
	Paths        map[n.PathID]int `json:"paths"`
}

func portableName(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 200 || strings.TrimSpace(s) != s || strings.HasSuffix(s, ".") || strings.ContainsAny(s, `/\:<>"|?*`) || clipboard.IsIgnoredClipboardFile(s) {
		return false
	}
	for _, r := range s {
		if r < 32 || r == 127 {
			return false
		}
	}
	base := strings.ToUpper(strings.Split(s, ".")[0])
	if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || base == "CONIN$" || base == "CONOUT$" || strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
		return false
	}
	return true
}

type bulkSource struct {
	file   *os.File
	size   int
	digest string
}
type bulkContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r bulkContextReader) Read(p []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.r.Read(p)
}

// buildBulk validates a snapshot of the selected item before any network
// dialing. The private spool is anonymous or delete-on-close before payload
// bytes are written, under the installation identity-directory lease.
func buildBulk(ctx context.Context, s *clipboard.Service, id, root string, maxBytes int, minFree int64, expectedSHA string) (result *bulkSource, err error) {
	item, e := s.Get(ctx, id)
	if e != nil {
		return nil, e
	}
	if expectedSHA != "" && item.SHA256 != expectedSHA {
		return nil, ErrSyncSHAMismatch
	}
	if item.Deleted || !item.Materialized || item.ByteSize <= 0 || item.ByteSize > int64(maxBytes) {
		return nil, clipboard.ErrInvalidInput
	}
	if e := networkidentity.ValidatePrivateStorageObject(root, true); e != nil {
		return nil, e
	}
	manifest := bulkManifest{Kind: item.Kind, MIME: item.MIME}
	var files []*os.File
	defer func() {
		for _, f := range files {
			f.Close()
		}
	}()
	var imageData []byte
	total := 0
	switch item.Kind {
	case clipboard.KindImage:
		if item.ByteSize > clipboard.MaxImageBytes {
			return nil, clipboard.ErrItemTooLarge
		}
		c, e := s.ReadContent(ctx, item)
		if e != nil {
			return nil, e
		}
		if len(c.Data) == 0 || len(c.Data) > clipboard.MaxImageBytes {
			return nil, clipboard.ErrItemTooLarge
		}
		imageData = c.Data
		total = len(imageData)
	case clipboard.KindFile:
		if len(item.Files) == 0 || len(item.Files) > 32 {
			return nil, clipboard.ErrInvalidInput
		}
		used := map[string]bool{}
		for _, path := range item.Files {
			if e = ctx.Err(); e != nil {
				return nil, e
			}
			name := filepath.Base(path)
			key := strings.ToLower(name)
			if !portableName(name) || used[key] {
				return nil, clipboard.ErrInvalidInput
			}
			used[key] = true
			info, e := os.Lstat(path)
			if e != nil || !info.Mode().IsRegular() {
				return nil, clipboard.ErrInvalidInput
			}
			if info.Size() < 0 || info.Size() > int64(maxBytes-total) {
				return nil, clipboard.ErrItemTooLarge
			}
			f, e := os.Open(path)
			if e != nil {
				return nil, e
			}
			files = append(files, f)
			actual, e := f.Stat()
			if e != nil || !os.SameFile(info, actual) || !actual.Mode().IsRegular() || actual.Size() != info.Size() {
				return nil, clipboard.ErrInvalidInput
			}
			manifest.Members = append(manifest.Members, bulkMember{name, int(info.Size())})
			total += int(info.Size())
		}
		if total <= 0 {
			return nil, clipboard.ErrEmptyContent
		}
	default:
		return nil, clipboard.ErrInvalidKind
	}
	meta, e := json.Marshal(manifest)
	if e != nil || len(meta) > 8188 {
		return nil, clipboard.ErrInvalidInput
	}
	if e = diskspace.Require(root, int64(total)+int64(len(meta))+4, minFree); e != nil {
		return nil, e
	}
	spool, e := networkidentity.CreatePrivateSpool(root)
	if e != nil {
		return nil, e
	}
	keep := false
	defer func() {
		if !keep {
			spool.Close()
		}
	}()
	digest := sha256.New()
	out := io.MultiWriter(spool, digest)
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(meta)))
	if _, e = out.Write(size[:]); e != nil {
		return nil, e
	}
	if _, e = out.Write(meta); e != nil {
		return nil, e
	}
	if item.Kind == clipboard.KindImage {
		if _, e = out.Write(imageData); e != nil {
			return nil, e
		}
	} else {
		names, hashes := []string{}, []string{}
		buf := make([]byte, 128<<10)
		for i, f := range files {
			member := manifest.Members[i]
			h := blake3.New()
			n, e := io.CopyBuffer(io.MultiWriter(out, h), io.LimitReader(bulkContextReader{ctx, f}, int64(member.Size)), buf)
			if e != nil {
				return nil, e
			}
			if n != int64(member.Size) {
				return nil, ErrSyncSHAMismatch
			}
			var extra [1]byte
			if n, e := f.Read(extra[:]); n != 0 || e != io.EOF {
				return nil, ErrSyncSHAMismatch
			}
			names = append(names, member.Name)
			hashes = append(hashes, hex.EncodeToString(h.Sum(nil)))
		}
		if sha256HexBytes(clipboard.FilePackageIdentity(names, hashes, int64(total))) != item.SHA256 {
			return nil, ErrSyncSHAMismatch
		}
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	keep = true
	return &bulkSource{file: spool, size: 4 + len(meta) + total, digest: hex.EncodeToString(digest.Sum(nil))}, nil
}
func ingestBulk(ctx context.Context, s *clipboard.Service, peer n.NodeID, raw io.Reader, total, maxBytes int, minFree int64) error {
	if total < 5 {
		return clipboard.ErrInvalidInput
	}
	var prefix [4]byte
	if _, e := io.ReadFull(raw, prefix[:]); e != nil {
		return e
	}
	size := int(binary.BigEndian.Uint32(prefix[:]))
	if size <= 0 || size > 8188 || size > total-4 {
		return clipboard.ErrInvalidInput
	}
	meta := make([]byte, size)
	if _, e := io.ReadFull(raw, meta); e != nil {
		return e
	}
	var m bulkManifest
	dec := json.NewDecoder(bytes.NewReader(meta))
	dec.DisallowUnknownFields()
	if e := dec.Decode(&m); e != nil {
		return e
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return clipboard.ErrInvalidInput
	}
	payload := total - 4 - size
	if payload <= 0 || payload > maxBytes {
		return clipboard.ErrItemTooLarge
	}
	switch m.Kind {
	case clipboard.KindImage:
		if len(m.Members) != 0 || payload > clipboard.MaxImageBytes {
			return clipboard.ErrInvalidInput
		}
		data := make([]byte, payload)
		if _, e := io.ReadFull(raw, data); e != nil {
			return e
		}
		cfg, format, e := image.DecodeConfig(bytes.NewReader(data))
		if e != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > clipboard.MaxImagePixels {
			return clipboard.ErrInvalidInput
		}
		switch format {
		case "png", "jpeg", "gif", "webp":
		default:
			return clipboard.ErrInvalidInput
		}
		_, e = s.Ingest(ctx, clipboard.IngestInput{Kind: m.Kind, MIME: "image/" + format, Data: data, SourceDevice: string(peer), SourceApp: "aih-fabric", SyncedAtMs: time.Now().UnixMilli()})
		return e
	case clipboard.KindFile:
		if len(m.Members) == 0 || len(m.Members) > 32 {
			return clipboard.ErrInvalidInput
		}
		used := map[string]bool{}
		members := make([]clipboard.StreamMember, 0, len(m.Members))
		remaining := payload
		for _, v := range m.Members {
			key := strings.ToLower(v.Name)
			if !portableName(v.Name) || used[key] || v.Size < 0 || v.Size > remaining {
				return clipboard.ErrInvalidInput
			}
			used[key] = true
			remaining -= v.Size
			members = append(members, clipboard.StreamMember{Name: v.Name, Size: int64(v.Size)})
		}
		if remaining != 0 {
			return clipboard.ErrInvalidInput
		}
		_, e := s.IngestFileStream(ctx, members, raw, string(peer), minFree)
		return e
	default:
		return clipboard.ErrInvalidKind
	}
}

type bulkKey struct {
	Peer   n.NodeID
	Epoch  uint64
	Digest string
}

func (r *BulkReceiver) Receive(ctx context.Context, s *clipboard.Service, ch *nf.Channel) error {
	if s == nil || ch.Service() != FabricBulkService {
		return n.ErrService
	}
	// A local trust change closes this channel and cancels the disk work,
	// including context-aware SQLite and staged file writes.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ch.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	defer func() { cancel(); <-watchDone }()

	if e := ch.SetDeadline(time.Now().Add(10 * time.Second)); e != nil {
		return bulkPhase("header-read", e)
	}
	raw, e := readTextFrame(ch)
	if e != nil {
		return bulkPhase("header-read", e)
	}
	var h bulkHeader
	if e = json.Unmarshal(raw, &h); e != nil {
		return e
	}
	if !isSHA256(h.Digest) || !isSHA256(h.ChunkSHA) || h.Total <= 0 || h.Total > r.maxBytes+bulkManifestOverhead || h.Index < 0 || h.Index >= (h.Total+bulkChunk-1)/bulkChunk {
		return clipboard.ErrInvalidInput
	}
	k := bulkKey{ch.Peer(), ch.Epoch(), h.Digest}
	// Preflight only after mTLS identity, service and epoch have been checked.
	// Missing chunks request a body; known chunks return a bound receipt.
	ack, e := r.preflight(ctx, k, h)
	if e != nil {
		return bulkPhase("preflight", e)
	}
	if e = writeBulkReceipt(ch, ack); e != nil || !ack.Need {
		return bulkPhase("preflight-write", e)
	}
	length := min(bulkChunk, h.Total-h.Index*bulkChunk)
	data := make([]byte, length)
	if e = readBulkPayload(ch, data); e != nil {
		return bulkPhase("payload-read", e)
	}
	if sha256HexBytes(data) != h.ChunkSHA {
		return bulkPhase("payload-verify", ErrSyncSHAMismatch)
	}
	// The payload is already bounded and verified. Disk finalization can
	// take longer than an ordinary chunk on a large or slow filesystem.
	finalize, finishFinalize := context.WithTimeout(ctx, bulkReceiptTimeout)
	defer finishFinalize()
	if e = ch.SetDeadline(time.Now().Add(bulkReceiptTimeout)); e != nil {
		return e
	}
	ack, e = r.store(finalize, s, k, h, data)
	if e != nil {
		return bulkPhase("persist", e)
	}
	return bulkPhase("receipt-write", writeBulkReceipt(ch, ack))
}
func writeBulkReceipt(ch *nf.Channel, ack bulkReceipt) error {
	raw, e := json.Marshal(ack)
	if e != nil {
		return e
	}
	return writeTextFrame(ch, raw)
}
func ServeBulkTCP(ctx context.Context, l net.Listener, m *nf.Manager, s *clipboard.Service, r *BulkReceiver) error {
	return serveBulkTCP(ctx, l, m, s, r, false)
}
func ServeBulkTCPSession(ctx context.Context, l net.Listener, m *nf.Manager, s *clipboard.Service, r *BulkReceiver) error {
	return serveBulkTCP(ctx, l, m, s, r, true)
}
func serveBulkTCP(ctx context.Context, l net.Listener, m *nf.Manager, s *clipboard.Service, r *BulkReceiver, session bool) error {

	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	life, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(life, func() { l.Close() })
	defer func() { cancel(); stop(); l.Close(); wg.Wait() }()
	for {
		raw, e := l.Accept()
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			return e
		}
		select {
		case slots <- struct{}{}:
		default:
			raw.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			defer raw.Close()
			stop := context.AfterFunc(life, func() { raw.Close() })
			defer stop()
			ch, e := m.Accept(life, raw, FabricBulkService)
			if e != nil {
				return
			}
			defer ch.Close()
			if session {
				e = r.ReceiveSession(life, s, ch, func() bool {
					select {
					case <-ch.Done():
						return false
					default:
						return life.Err() == nil
					}
				})
			} else {
				e = r.Receive(life, s, ch)
			}
			if e != nil && life.Err() == nil {
				phase, reason := BulkFailureDetails(e)
				log.Printf("fabric bulk receiver failure phase=%s reason=%s", phase, reason)
			}
		}()
	}
}

// At most two explicitly confirmed lanes. Only opt-in adaptive-failover may
// reassign a pre-channel failed chunk. No application replay.
func SendFabricBulk(ctx context.Context, s *clipboard.Service, d *nf.Dialer, gate *BulkGate, item, root string, maxBytes int, minFree int64, paths []n.Candidate, schedule BulkSchedule) (BulkResult, error) {
	return SendFabricBulkObserved(ctx, s, d, gate, item, root, maxBytes, minFree, paths, schedule, 0, "", nil)
}

// BulkProgress reports confirmed chunks only. It contains no shared mutable maps.
type BulkProgress struct {
	TotalChunks     int `json:"totalChunks"`
	TotalBytes      int `json:"totalBytes"`
	ConfirmedChunks int `json:"confirmedChunks"`
	ConfirmedBytes  int `json:"confirmedBytes"`
	SentBytes       int `json:"sentBytes"`
	ReusedChunks    int `json:"reusedChunks"`
}

// SendFabricBulkObserved pins the admission-time trust epoch and item SHA when
// supplied. The observer is serialized and must not block on network I/O.
func SendFabricBulkObserved(ctx context.Context, s *clipboard.Service, d *nf.Dialer, gate *BulkGate, item, root string, maxBytes int, minFree int64, paths []n.Candidate, schedule BulkSchedule, expectedEpoch uint64, expectedSHA string, observe func(BulkProgress)) (BulkResult, error) {
	if d == nil {
		return BulkResult{}, n.ErrPath
	}
	vs, e := d.CapturePathVersions(ctx, paths)
	if e != nil {
		return BulkResult{}, e
	}
	return SendFabricBulkVersioned(ctx, s, d, gate, item, root, maxBytes, minFree, vs, schedule, expectedEpoch, expectedSHA, observe)
}

// SendFabricBulkVersioned carries the original admission versions through
// the whole task, including waits, failover, idle controls and receipts.
func SendFabricBulkVersioned(ctx context.Context, s *clipboard.Service, d *nf.Dialer, gate *BulkGate, item, root string, maxBytes int, minFree int64, versions []n.PathVersion, schedule BulkSchedule, expectedEpoch uint64, expectedSHA string, observe func(BulkProgress)) (BulkResult, error) {
	if d == nil || s == nil || gate == nil {
		return BulkResult{}, n.ErrPath
	}
	versions = append([]n.PathVersion(nil), versions...)
	paths := make([]n.Candidate, len(versions))
	byID := make(map[n.PathID]n.PathVersion, len(versions))
	for i, v := range versions {
		paths[i] = v.Candidate
		byID[v.Candidate.ID] = v
	}

	if schedule == "" {
		schedule = BulkScheduleFixed
	}
	result := BulkResult{Schedule: schedule, Paths: map[n.PathID]int{}, PathStats: map[n.PathID]BulkPathStats{}}
	if schedule != BulkScheduleFixed && schedule != BulkScheduleAdaptive && schedule != BulkScheduleFailover && schedule != BulkScheduleWeighted {
		return result, n.ErrPathMode
	}
	if len(paths) < 1 || len(paths) > 2 || maxBytes < DefaultBulkMaxBytes || maxBytes > MaxBulkBytes || minFree < DefaultBulkMinFreeBytes {
		return result, n.ErrPath
	}
	if schedule == BulkScheduleWeighted {
		if e := ValidateWeightedBulkPaths(paths); e != nil {
			return result, e
		}
	}
	epoch, e := d.PinnedVersionsEpoch(ctx, versions, expectedEpoch)
	if e != nil {
		return result, e
	}
	validate := func() error { _, e := d.PinnedVersionsEpoch(ctx, versions, epoch); return e }
	source, e := buildBulk(ctx, s, item, root, maxBytes, minFree, expectedSHA)
	if e != nil {
		return result, e
	}
	defer source.file.Close()
	digest := source.digest
	count := (source.size + bulkChunk - 1) / bulkChunk
	report := func() {
		if observe != nil {
			observe(BulkProgress{TotalChunks: count, TotalBytes: source.size, ConfirmedChunks: result.Chunks, ConfirmedBytes: result.Bytes, SentBytes: result.SentBytes, ReusedChunks: result.ReusedChunks})
		}
	}
	report()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	complete := false
	// Each lane reserves its initial index. Adaptive workers claim subsequent
	// unassigned indices after receipt. A pre-dial unavailable lane retires,
	// retaining its unsent index for a single, bounded recovery pass.
	next := len(paths)
	claim := func() int { mu.Lock(); defer mu.Unlock(); i := next; next++; return i }
	fail := func(e error) {
		mu.Lock()
		if first == nil {
			first = e
		}
		mu.Unlock()
		cancel()
	}
	type missed struct {
		lane, index int
		err         error
	}
	var missedChunks []missed
	sessions := map[n.PathID]*bulkStreamSession{}
	for _, c := range paths {
		switch c.Transport {
		case "relay-session", "tcp-session":
			sessions[c.ID] = &bulkStreamSession{}
		case "relay-session-heartbeat", "tcp-session-heartbeat":
			sessions[c.ID] = &bulkStreamSession{heartbeat: true}
		case "tcp-session-idle", "relay-session-idle":
			sessions[c.ID] = &bulkStreamSession{heartbeat: true, idleHeartbeat: true}
		}
	}
	defer func() {
		for _, session := range sessions {
			session.close()
		}
	}()
	waitQUIC := func(c n.Candidate, waitFor func(context.Context) error) error {
		for {
			life, stop := context.WithTimeout(ctx, nf.QUICBulkIdleInterval)
			e := waitFor(life)
			stop()
			if e == nil {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !errors.Is(e, context.DeadlineExceeded) {
				return e
			}
			if _, e = d.PinnedVersionsEpoch(ctx, versions, epoch); e != nil {
				return e
			}
			confirmed, e := d.MaintainBulkIdleVersion(ctx, byID[c.ID], epoch)
			mu.Lock()
			if confirmed {
				result.QUICIdleHeartbeats++
			}
			if e != nil {
				result.QUICIdleHeartbeatFailures++
			}
			mu.Unlock()
			if e != nil {
				return e
			}
		}
	}
	run := func(c n.Candidate, i int, buffer []byte) (bool, error) {
		session := sessions[c.ID]
		previousPings, previousIdle := 0, 0
		var previousMs int64
		if session != nil {
			previousPings, previousIdle, previousMs = session.heartbeats, session.idleHeartbeats, session.heartbeatMs
		}
		var waitErr error
		if session != nil {
			waitErr = session.waitGate(ctx, gate, func() error { _, e := d.PinnedVersionsEpoch(ctx, versions, epoch); return e })
			// Include idle challenges even if the gate or later validation fails.
			mu.Lock()
			result.SessionHeartbeats += session.heartbeats - previousPings
			result.SessionHeartbeatMs += session.heartbeatMs - previousMs
			result.SessionIdleHeartbeats += session.idleHeartbeats - previousIdle
			if errors.Is(waitErr, ErrBulkHeartbeat) {
				result.SessionHeartbeatFailures++
			}
			mu.Unlock()
		} else if c.Transport == "quic-mux-idle" || c.Transport == "quic-mux-shared" {
			waitErr = waitQUIC(c, gate.Wait)
		} else {
			waitErr = gate.Wait(ctx)
		}
		if waitErr != nil {
			return false, waitErr
		}

		if e := ctx.Err(); e != nil {
			return false, e
		}
		if _, e := d.PinnedVersionsEpoch(ctx, versions, epoch); e != nil {
			return false, e
		}
		chunk := buffer[:min(bulkChunk, source.size-i*bulkChunk)]
		if _, e := source.file.ReadAt(chunk, int64(i*bulkChunk)); e != nil {
			return false, e
		}
		h := bulkHeader{Digest: digest, Index: i, Total: source.size, ChunkSHA: sha256HexBytes(chunk)}
		// Only the original first assignment can retire a fresh QUIC lane
		// before dialing. A reassignment or a later stream uses the established policy.
		if schedule == BulkScheduleFailover && len(paths) == 2 && i < len(paths) && paths[i].ID == c.ID {
			if err := nf.CheckInitialBulkQUICRoute(ctx, c); err != nil {
				return nf.IsPathUnavailable(err), bulkPhase("dial", err)
			}
		}
		started := time.Now()
		var ack bulkReceipt
		var sent, unavailable bool
		var e error
		if session != nil {
			previousPings, previousMs = session.heartbeats, session.heartbeatMs
			ack, sent, unavailable, e = session.send(ctx, d, byID[c.ID], h, chunk, epoch, validate)
		} else {
			ack, sent, unavailable, e = sendBulkChunk(ctx, d, byID[c.ID], h, chunk, epoch, validate)
		}
		elapsed := time.Since(started).Milliseconds()
		mu.Lock()
		defer mu.Unlock()
		if session != nil {
			result.SessionHeartbeats += session.heartbeats - previousPings
			result.SessionHeartbeatMs += session.heartbeatMs - previousMs
			if errors.Is(e, ErrBulkHeartbeat) {
				result.SessionHeartbeatFailures++
			}
		}
		if e != nil {
			return unavailable, fmt.Errorf("bulk path %s chunk %d: %w", c.ID, i, e)
		}
		result.Chunks++
		if session != nil {
			if c.Transport == "relay-session" || c.Transport == "relay-session-heartbeat" || c.Transport == "relay-session-idle" {
				result.RelaySessionChunks++
				if session.chunks == 1 {
					result.RelaySessions++
				}
			} else {
				result.TCPSessionChunks++
				if session.chunks == 1 {
					result.TCPSessions++
				}
			}
		}
		result.Bytes += len(chunk)
		result.Paths[c.ID]++
		stats := result.PathStats[c.ID]
		stats.Chunks++
		stats.OperationMs += elapsed
		if sent {
			result.SentBytes += len(chunk)
			stats.PayloadBytes += len(chunk)
		} else {
			result.ReusedChunks++
			stats.ReusedChunks++
		}
		result.PathStats[c.ID] = stats
		complete = complete || ack.Complete
		report()
		return false, nil
	}
	if schedule == BulkScheduleWeighted {
		waitWindow := func(c n.Candidate, done <-chan struct{}) error {
			waitFor := func(life context.Context) error {
				select {
				case <-done:
					return nil
				default:
				}
				select {
				case <-done:
					return nil
				case <-life.Done():
					return life.Err()
				}
			}
			session := sessions[c.ID]
			if session == nil {
				if c.Transport == "quic-mux-idle" || c.Transport == "quic-mux-shared" {
					return waitQUIC(c, waitFor)
				}
				return waitFor(ctx)
			}
			beforePings, beforeIdle, beforeMs := session.heartbeats, session.idleHeartbeats, session.heartbeatMs
			err := session.waitIdle(ctx, waitFor, func() error { _, e := d.PinnedVersionsEpoch(ctx, versions, epoch); return e })
			mu.Lock()
			result.SessionHeartbeats += session.heartbeats - beforePings
			result.SessionIdleHeartbeats += session.idleHeartbeats - beforeIdle
			result.SessionHeartbeatMs += session.heartbeatMs - beforeMs
			if errors.Is(err, ErrBulkHeartbeat) {
				result.SessionHeartbeatFailures++
			}
			mu.Unlock()
			return err
		}
		windows, e := runWeightedBulk(ctx, cancel, paths, count, result.PathStats, run, waitWindow)
		result.WeightWindows = windows
		if e != nil {
			return result, e
		}
	} else {
		for lane, c := range paths {
			wg.Add(1)
			go func() {
				defer wg.Done()
				buffer := make([]byte, bulkChunk)
				for i := lane; i < count; {
					unavailable, e := run(c, i, buffer)
					if e != nil {
						if schedule == BulkScheduleFailover && len(paths) == 2 && unavailable && ctx.Err() == nil {
							mu.Lock()
							stats := result.PathStats[c.ID]
							stats.Unavailable = true
							result.PathStats[c.ID] = stats
							missedChunks = append(missedChunks, missed{lane, i, e})
							mu.Unlock()
							return
						}
						fail(e)
						return
					}
					if schedule == BulkScheduleFixed {
						i += len(paths)
					} else {
						i = claim()
					}
				}
			}()
		}
		wg.Wait()
	}
	if first != nil {
		return result, first
	}
	if len(missedChunks) > 0 {
		if len(missedChunks) != 1 {
			return result, missedChunks[0].err
		}
		m := missedChunks[0]
		survivor := paths[1-m.lane]
		// The survivor has exhausted all unassigned indices. Only the one
		// pre-channel failed index can be retried, on the originally approved
		// other lane. A second error of any kind is terminal.
		if _, e := run(survivor, m.index, make([]byte, bulkChunk)); e != nil {
			return result, e
		}
		result.ReassignedChunks++
	}

	if _, e := d.PinnedVersionsEpoch(ctx, versions, epoch); e != nil {
		return result, e
	}
	for _, session := range sessions {
		if e := validate(); e != nil {
			return result, e
		}
		if e := session.finish(ctx); e != nil {
			return result, e
		}
	}
	if e := validate(); e != nil {
		return result, e
	}
	if !complete || result.Chunks != count {
		return result, fmt.Errorf("fabric_bulk_receipt_incomplete")
	}
	return result, nil
}
func sendBulkChunk(ctx context.Context, d *nf.Dialer, v n.PathVersion, h bulkHeader, chunk []byte, epoch uint64, validate func() error) (bulkReceipt, bool, bool, error) {
	c := v.Candidate
	var ack bulkReceipt
	ch, e := d.DialPathVersion(ctx, n.Request{Source: c.Source, Target: c.Target, Service: FabricBulkService, Path: c.ID, AllowedModes: map[n.Mode]bool{c.Mode: true}}, v)
	if e != nil {
		return ack, false, nf.IsPathUnavailable(e), bulkPhase("dial", e)
	}
	defer ch.Close()
	if ch.Epoch() != epoch {
		return ack, false, false, n.ErrEpoch
	}
	if e = ctx.Err(); e != nil {
		return ack, false, false, e
	}
	stop := context.AfterFunc(ctx, func() { ch.Close() })
	defer stop()
	return exchangeBulkChunk(ch, h, chunk, validate)
}
func exchangeBulkChunk(ch *nf.Channel, h bulkHeader, chunk []byte, validate func() error) (bulkReceipt, bool, bool, error) {
	var ack bulkReceipt
	if e := ch.SetDeadline(time.Now().Add(10 * time.Second)); e != nil {
		return ack, false, false, bulkPhase("header", e)
	}
	meta, e := json.Marshal(h)
	if e != nil {
		return ack, false, false, e
	}
	if e = validate(); e != nil {
		return ack, false, false, e
	}
	if e = writeTextFrame(ch, meta); e != nil {
		return ack, false, false, bulkPhase("header", e)
	}
	read := func() (bulkReceipt, error) {
		var a bulkReceipt
		raw, e := readTextFrame(ch)
		if e != nil {
			return a, e
		}
		if e = json.Unmarshal(raw, &a); e != nil {
			return a, e
		}
		if a.Digest != h.Digest || a.Index != h.Index || (a.Need && a.Complete) {
			return a, ErrSyncSHAMismatch
		}
		return a, nil
	}
	ack, e = read()
	if e != nil {
		return ack, false, false, bulkPhase("preflight", e)
	}
	if e = validate(); e != nil {
		return ack, false, false, e
	}
	if !ack.Need {
		return ack, false, false, nil
	}
	if e = writeBulkPayload(ch, chunk); e != nil {
		return ack, true, false, bulkPhase("payload-write", e)
	}
	if e = ch.SetReadDeadline(time.Now().Add(bulkPayloadLimit + bulkReceiptTimeout)); e != nil {
		return ack, true, false, bulkPhase("receipt", e)
	}
	ack, e = read()
	if e != nil {
		return ack, true, false, bulkPhase("receipt", e)
	}
	if e == nil {
		e = validate()
	}
	if e == nil && ack.Need {
		e = ErrSyncSHAMismatch
	}
	return ack, true, false, e
}
