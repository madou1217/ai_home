package clipboardruntime

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/core/filehash"
	n "github.com/madou1217/ai_home/core/network"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

const FabricBulkService = nf.ClipboardBulkService
const bulkMax = 32 << 20
const bulkChunk = 512 << 10
const bulkWireMax = bulkMax + 8192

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
type BulkResult struct {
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
func buildBulk(ctx context.Context, s *clipboard.Service, id string) ([]byte, error) {
	item, e := s.Get(ctx, id)
	if e != nil {
		return nil, e
	}
	if item.Deleted || !item.Materialized || item.ByteSize <= 0 || item.ByteSize > bulkMax {
		return nil, clipboard.ErrInvalidInput
	}
	manifest := bulkManifest{Kind: item.Kind, MIME: item.MIME}
	var data bytes.Buffer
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
		data.Write(c.Data)
	case clipboard.KindFile:
		if len(item.Files) == 0 || len(item.Files) > 32 {
			return nil, clipboard.ErrInvalidInput
		}
		names, hashes := []string{}, []string{}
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
			if info.Size() > int64(bulkMax-data.Len()) {
				return nil, clipboard.ErrItemTooLarge
			}
			f, e := os.Open(path)
			if e != nil {
				return nil, e
			}
			actual, e := f.Stat()
			if e != nil || !os.SameFile(info, actual) || !actual.Mode().IsRegular() {
				f.Close()
				return nil, clipboard.ErrInvalidInput
			}
			raw, e := io.ReadAll(io.LimitReader(f, int64(bulkMax-data.Len())+1))
			f.Close()
			if e != nil {
				return nil, e
			}
			if len(raw) > bulkMax-data.Len() || int64(len(raw)) != info.Size() {
				return nil, clipboard.ErrItemTooLarge
			}
			names = append(names, name)
			hashes = append(hashes, filehash.Blake3Hex(raw))
			manifest.Members = append(manifest.Members, bulkMember{name, len(raw)})
			data.Write(raw)
		}
		if sha256HexBytes(clipboard.FilePackageIdentity(names, hashes, int64(data.Len()))) != item.SHA256 {
			return nil, ErrSyncSHAMismatch
		}
	default:
		return nil, clipboard.ErrInvalidKind
	}
	meta, e := json.Marshal(manifest)
	if e != nil || len(meta) > 8188 {
		return nil, clipboard.ErrInvalidInput
	}
	var out bytes.Buffer
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(meta)))
	out.Write(size[:])
	out.Write(meta)
	out.Write(data.Bytes())
	return out.Bytes(), nil
}
func ingestBulk(ctx context.Context, s *clipboard.Service, peer n.NodeID, raw []byte) error {
	if len(raw) < 5 {
		return clipboard.ErrInvalidInput
	}
	size := int(binary.BigEndian.Uint32(raw[:4]))
	if size <= 0 || size > 8188 || size > len(raw)-4 {
		return clipboard.ErrInvalidInput
	}
	var m bulkManifest
	dec := json.NewDecoder(bytes.NewReader(raw[4 : 4+size]))
	dec.DisallowUnknownFields()
	if e := dec.Decode(&m); e != nil {
		return e
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return clipboard.ErrInvalidInput
	}
	raw = raw[4+size:]
	if len(raw) == 0 || len(raw) > bulkMax {
		return clipboard.ErrItemTooLarge
	}
	input := clipboard.IngestInput{Kind: m.Kind, SourceDevice: string(peer), SourceApp: "aih-fabric", SyncedAtMs: time.Now().UnixMilli()}
	switch m.Kind {
	case clipboard.KindImage:
		if len(m.Members) != 0 || len(raw) > clipboard.MaxImageBytes {
			return clipboard.ErrInvalidInput
		}
		cfg, format, e := image.DecodeConfig(bytes.NewReader(raw))
		if e != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > clipboard.MaxImagePixels {
			return clipboard.ErrInvalidInput
		}
		switch format {
		case "png", "jpeg", "gif", "webp":
			input.MIME = "image/" + format
		default:
			return clipboard.ErrInvalidInput
		}
		input.Data = raw
	case clipboard.KindFile:
		if len(m.Members) == 0 || len(m.Members) > 32 {
			return clipboard.ErrInvalidInput
		}
		used := map[string]bool{}
		for _, v := range m.Members {
			key := strings.ToLower(v.Name)
			if !portableName(v.Name) || used[key] || v.Size < 0 || v.Size > len(raw) {
				return clipboard.ErrInvalidInput
			}
			used[key] = true
			input.FilePayload = append(input.FilePayload, clipboard.MaterializedFile{Name: v.Name, Data: raw[:v.Size]})
			raw = raw[v.Size:]
		}
		if len(raw) != 0 {
			return clipboard.ErrInvalidInput
		}
	default:
		return clipboard.ErrInvalidKind
	}
	_, e := s.Ingest(ctx, input)
	return e
}

type bulkKey struct {
	Peer   n.NodeID
	Epoch  uint64
	Digest string
}
type bulkJob struct {
	total   int
	chunks  map[int][]byte
	updated time.Time
}
type bulkComplete struct {
	total   int
	hashes  map[int]string
	updated time.Time
}
type BulkReceiver struct {
	mu        sync.Mutex
	jobs      map[bulkKey]*bulkJob
	completed map[bulkKey]bulkComplete
}

func NewBulkReceiver() *BulkReceiver {
	return &BulkReceiver{jobs: map[bulkKey]*bulkJob{}, completed: map[bulkKey]bulkComplete{}}
}
func (r *BulkReceiver) Receive(ctx context.Context, s *clipboard.Service, ch *nf.Channel) error {
	if s == nil || ch.Service() != FabricBulkService {
		return n.ErrService
	}
	if e := ch.SetDeadline(time.Now().Add(10 * time.Second)); e != nil {
		return e
	}
	raw, e := readTextFrame(ch)
	if e != nil {
		return e
	}
	var h bulkHeader
	if e = json.Unmarshal(raw, &h); e != nil {
		return e
	}
	if !isSHA256(h.Digest) || !isSHA256(h.ChunkSHA) || h.Total <= 0 || h.Total > bulkWireMax || h.Index < 0 || h.Index >= (h.Total+bulkChunk-1)/bulkChunk {
		return clipboard.ErrInvalidInput
	}
	k := bulkKey{ch.Peer(), ch.Epoch(), h.Digest}
	// Preflight only after mTLS identity, service and epoch have been checked.
	// Missing chunks request a body; known chunks return a bound receipt.
	ack, e := r.preflight(k, h)
	if e != nil {
		return e
	}
	if e = writeBulkReceipt(ch, ack); e != nil || !ack.Need {
		return e
	}
	length := min(bulkChunk, h.Total-h.Index*bulkChunk)
	data := make([]byte, length)
	if _, e = io.ReadFull(ch, data); e != nil {
		return e
	}
	if sha256HexBytes(data) != h.ChunkSHA {
		return ErrSyncSHAMismatch
	}
	ack, e = r.store(ctx, s, k, h, data)
	if e != nil {
		return e
	}
	return writeBulkReceipt(ch, ack)
}
func writeBulkReceipt(ch *nf.Channel, ack bulkReceipt) error {
	raw, e := json.Marshal(ack)
	if e != nil {
		return e
	}
	return writeTextFrame(ch, raw)
}
func (r *BulkReceiver) pruneLocked(now time.Time) {
	for k, v := range r.jobs {
		if now.Sub(v.updated) > 2*time.Minute {
			delete(r.jobs, k)
		}
	}
	for k, v := range r.completed {
		if now.Sub(v.updated) > 2*time.Minute {
			delete(r.completed, k)
		}
	}
}

// RunCleanup releases expired partial transfers even without further traffic.
func (r *BulkReceiver) RunCleanup(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	defer func() { r.mu.Lock(); clear(r.jobs); clear(r.completed); r.mu.Unlock() }()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			r.mu.Lock()
			r.pruneLocked(now)
			r.mu.Unlock()
		}
	}
}
func (r *BulkReceiver) preflight(k bulkKey, h bulkHeader) (bulkReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(time.Now())
	return r.preflightLocked(k, h)
}
func (r *BulkReceiver) preflightLocked(k bulkKey, h bulkHeader) (bulkReceipt, error) {
	ack := bulkReceipt{Digest: h.Digest, Index: h.Index}
	if v, ok := r.completed[k]; ok {
		if v.total != h.Total || v.hashes[h.Index] != h.ChunkSHA {
			return ack, ErrSyncSHAMismatch
		}
		ack.Complete = true
		return ack, nil
	}
	if job := r.jobs[k]; job != nil {
		if job.total != h.Total {
			return ack, clipboard.ErrInvalidInput
		}
		if old, ok := job.chunks[h.Index]; ok {
			if sha256HexBytes(old) != h.ChunkSHA {
				return ack, ErrSyncSHAMismatch
			}
			return ack, nil
		}
	} else if len(r.jobs) >= 2 {
		return ack, nf.ErrCapacity
	}
	ack.Need = true
	return ack, nil
}
func (r *BulkReceiver) store(ctx context.Context, s *clipboard.Service, k bulkKey, h bulkHeader, data []byte) (bulkReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ack, e := r.preflightLocked(k, h)
	if e != nil || !ack.Need {
		return ack, e
	}
	ack.Need = false
	now := time.Now()
	job := r.jobs[k]
	if job == nil {
		job = &bulkJob{total: h.Total, chunks: map[int][]byte{}}
		r.jobs[k] = job
	}
	job.chunks[h.Index] = data
	job.updated = now
	if len(job.chunks) == (h.Total+bulkChunk-1)/bulkChunk {
		combined := make([]byte, 0, h.Total)
		hashes := make(map[int]string, len(job.chunks))
		for i := 0; i < len(job.chunks); i++ {
			part := job.chunks[i]
			combined = append(combined, part...)
			hashes[i] = sha256HexBytes(part)
		}
		delete(r.jobs, k)
		if len(combined) != h.Total || sha256HexBytes(combined) != h.Digest {
			return ack, ErrSyncSHAMismatch
		}
		if e = ctx.Err(); e != nil {
			return ack, e
		}
		if e = ingestBulk(ctx, s, k.Peer, combined); e != nil {
			return ack, e
		}
		if len(r.completed) >= 32 {
			for old := range r.completed {
				delete(r.completed, old)
				break
			}
		}
		r.completed[k] = bulkComplete{total: h.Total, hashes: hashes, updated: now}
		ack.Complete = true
	}
	return ack, nil
}

func ServeBulkTCP(ctx context.Context, l net.Listener, m *nf.Manager, s *clipboard.Service, r *BulkReceiver) error {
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
			_ = r.Receive(life, s, ch)
		}()
	}
}

// One lane per explicitly confirmed path, at most two lanes. No silent
// reassignment on failure; a new confirmed request reuses verified chunks within the receiver memory window.
func SendFabricBulk(ctx context.Context, s *clipboard.Service, d *nf.Dialer, gate *BulkGate, item string, paths []n.Candidate) (BulkResult, error) {
	result := BulkResult{Paths: map[n.PathID]int{}}
	if len(paths) < 1 || len(paths) > 2 {
		return result, n.ErrPath
	}
	raw, e := buildBulk(ctx, s, item)
	if e != nil {
		return result, e
	}
	digest := sha256HexBytes(raw)
	count := (len(raw) + bulkChunk - 1) / bulkChunk
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	complete := false
	fail := func(e error) {
		mu.Lock()
		if first == nil {
			first = e
		}
		mu.Unlock()
		cancel()
	}
	for lane, c := range paths {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := lane; i < count; i += len(paths) {
				if e := gate.Wait(ctx); e != nil {
					fail(e)
					return
				}
				if e := ctx.Err(); e != nil {
					fail(e)
					return
				}
				chunk := raw[i*bulkChunk : min((i+1)*bulkChunk, len(raw))]
				h := bulkHeader{Digest: digest, Index: i, Total: len(raw), ChunkSHA: sha256HexBytes(chunk)}
				ack, sent, e := sendBulkChunk(ctx, d, c, h, chunk)
				if e != nil {
					fail(e)
					return
				}
				mu.Lock()
				result.Chunks++
				result.Bytes += len(chunk)
				if sent {
					result.SentBytes += len(chunk)
				} else {
					result.ReusedChunks++
				}
				result.Paths[c.ID]++
				complete = complete || ack.Complete
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if first != nil {
		return result, first
	}
	if !complete || result.Chunks != count {
		return result, fmt.Errorf("fabric_bulk_receipt_incomplete")
	}
	return result, nil
}
func sendBulkChunk(ctx context.Context, d *nf.Dialer, c n.Candidate, h bulkHeader, chunk []byte) (bulkReceipt, bool, error) {
	var ack bulkReceipt
	ch, e := d.DialPathPinned(ctx, n.Request{Source: c.Source, Target: c.Target, Service: FabricBulkService, Path: c.ID, AllowedModes: map[n.Mode]bool{c.Mode: true}}, c)
	if e != nil {
		return ack, false, e
	}
	defer ch.Close()
	stop := context.AfterFunc(ctx, func() { ch.Close() })
	defer stop()
	if e = ch.SetDeadline(time.Now().Add(10 * time.Second)); e != nil {
		return ack, false, e
	}
	meta, e := json.Marshal(h)
	if e != nil {
		return ack, false, e
	}
	if e = writeTextFrame(ch, meta); e != nil {
		return ack, false, e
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
	if e != nil || !ack.Need {
		return ack, false, e
	}
	if _, e = io.Copy(ch, bytes.NewReader(chunk)); e != nil {
		return ack, true, e
	}
	ack, e = read()
	if e == nil && ack.Need {
		e = ErrSyncSHAMismatch
	}
	return ack, true, e
}
