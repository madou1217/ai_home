package clipboardruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/core/network"
)

// A pinned Fabric path must carry small file content too. The HTTP envelope
// sender cannot honor Fabric-only routes; use the same request-scoped bulk
// worker as large files instead of failing or silently changing carriers.
func isExplicitFabricTransport(preferred string) bool {
	switch preferred {
	case "lan-direct", "quic-p2p", "wireguard", "rendezvous", "fabric-relay":
		return true
	default:
		return false
	}
}

func (s *Syncer) applyTransferSettings(settings clipboard.Settings) {
	if s == nil {
		return
	}
	lanes := settings.TransferLanes
	if lanes < 1 || lanes > 16 {
		lanes = transferLanesFromEnv()
	}
	chunkBytes := settings.TransferChunkBytes
	if chunkBytes < 256*1024 || chunkBytes > TransferMaxChunkBytes {
		chunkBytes = int64(transferChunkBytesFromEnv())
	}
	endpoints := append([]string(nil), settings.TransferEndpoints...)
	preferred := settings.PreferredTransport
	if normalized, ok := clipboard.NormalizePreferredTransport(preferred); ok {
		preferred = normalized
	} else {
		preferred = clipboard.DefaultPreferredTransport
	}
	s.transferMu.Lock()
	s.transferLanes = lanes
	s.transferChunkBytes = int(chunkBytes)
	s.transferEndpoints = endpoints
	s.preferredTransport = preferred
	s.transferMu.Unlock()
	s.laneLimiter.SetCapacity(lanes)
}

// startChunkedTransfer runs a file package outside the 5s sync pass so large
// packages do not block metadata. When Network Fabric P2P bulk paths are paired
// and healthy, it dispatches over Fabric multi-path first before falling back
// to multi-lane encrypted HTTP chunked transfer.
func (s *Syncer) startChunkedTransfer(profileID, endpoint, managementKey string, key []byte, item clipboard.Item, requestedAtMs int64) {
	if s == nil || s.Service == nil || len(key) != clipboard.SyncKeyBytes || !isSHA256(item.SHA256) {
		return
	}
	itemSHA := item.SHA256
	transferKey := profileID + "." + itemSHA
	s.transferMu.Lock()
	if s.activeTransfers == nil {
		s.activeTransfers = make(map[string]struct{})
	}
	if _, running := s.activeTransfers[transferKey]; running {
		s.transferMu.Unlock()
		return
	}
	lanes := s.transferLanes
	chunkBytes := s.transferChunkBytes
	configuredEndpoints := append([]string(nil), s.transferEndpoints...)
	preferred := s.preferredTransport
	s.activeTransfers[transferKey] = struct{}{}
	s.transferMu.Unlock()

	keyCopy := append([]byte(nil), key...)
	files := append([]string(nil), item.Files...)
	preview := item.Preview
	itemID := item.ID
	itemSize := item.ByteSize
	go func() {
		defer func() {
			s.transferMu.Lock()
			delete(s.activeTransfers, transferKey)
			s.transferMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), transferMaxDuration)
		defer cancel()
		allowed, err := s.beginContentTransfer(ctx, profileID, itemSHA, requestedAtMs)
		if err != nil || !allowed {
			if err != nil {
				log.Printf("[clipboard-transfer] request budget: %v", err)
			}
			return
		}
		active, err := s.peerContentRequestActive(ctx, endpoint, managementKey, itemSHA, requestedAtMs)
		if err != nil || !active {
			return
		}
		go s.watchContentRequest(ctx, cancel, endpoint, managementKey, itemSHA, requestedAtMs)

		// 1. Try Network Fabric multi-path P2P/QUIC/LAN bulk delivery first when paired & reachable.
		if s.tryFabricBulkTransfer(ctx, profileID, itemID, itemSHA, preview, itemSize, preferred) {
			s.finishContentTransfer(profileID, itemSHA, requestedAtMs)
			log.Printf("[clipboard-transfer] sha=%s complete via network-fabric", itemSHA[:12])
			return
		}

		if ctx.Err() != nil {
			return
		}

		// Explicit transport choices must never silently use another route.
		route, routeErr := s.selectHTTPRoute(endpoint, managementKey, preferred)
		if routeErr != nil {
			log.Printf("[clipboard-transfer] sha=%s failed: %v", itemSHA[:12], routeErr)
			return
		}
		if preferred != "auto" && preferred != "" {
			configuredEndpoints = nil
		}
		if err := s.sendChunkedTransfer(ctx, profileID, route.endpoint, route.managementKey, keyCopy, itemSHA, preview, files, lanes, chunkBytes, configuredEndpoints); err != nil {
			log.Printf("[clipboard-transfer] sha=%s failed: %v", itemSHA[:12], err)
			return
		}
		s.finishContentTransfer(profileID, itemSHA, requestedAtMs)
		log.Printf("[clipboard-transfer] sha=%s complete", itemSHA[:12])
	}()
}

func (s *Syncer) tryFabricBulkTransfer(ctx context.Context, profileID, itemID, itemSHA, preview string, totalBytes int64, preferred string) bool {
	s.fabricMu.RLock()
	bridge := s.fabric
	s.fabricMu.RUnlock()
	if bridge == nil {
		return false
	}
	binding, ok := s.currentPeerBinding(profileID)
	if !ok || !binding.Paired {
		return false
	}
	started := s.Clock()
	var lastBytes int64
	if s.meter != nil {
		s.meter.BeginTransfer(itemSHA, preview, "upload", preferred, 1, totalBytes, 0, started)
	}
	res, err := bridge.SendBulkViaFabric(ctx, binding, itemID, preferred, func(bytesDone, total int64, chunksDone, chunksTotal int, transport string) {
		if s.meter == nil {
			return
		}
		delta := bytesDone - lastBytes
		if delta > 0 {
			lastBytes = bytesDone
			s.meter.RecordBytes(transport, delta, bytesDone, chunksDone, s.Clock())
		}
	})
	if err != nil {
		phase, reason := BulkFailureDetails(err)
		log.Printf("[clipboard-transfer] sha=%s fabric transport=%s phase=%s reason=%s", itemSHA[:12], preferred, phase, reason)
		if s.meter != nil {
			s.meter.FinishTransfer("", 0, time.Since(started), false, s.Clock())
		}
		return false
	}
	if s.meter != nil {
		s.meter.FinishTransfer(res.Transport, res.Bytes, time.Duration(res.DurationMs)*time.Millisecond, true, s.Clock())
	}
	return true
}

func (s *Syncer) sendChunkedTransfer(ctx context.Context, profileID, endpoint, managementKey string, key []byte, itemSHA, preview string, files []string, lanes, chunkBytes int, configuredEndpoints []string) error {
	archivePath, payloadBytes, archiveSHA, err := buildFileArchiveFile(ctx, files)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(archivePath) }()
	archiveInfo, statErr := os.Stat(archivePath)
	if statErr != nil || archiveInfo.Size() <= 0 || !isSHA256(archiveSHA) {
		return clipboard.ErrEmptyContent
	}
	archiveBytes := archiveInfo.Size()
	if archiveBytes > TransferMaxPackageBytes {
		return clipboard.ErrItemTooLarge
	}
	if chunkBytes < 256*1024 {
		chunkBytes = transferChunkBytesFromEnv()
	}
	chunkSize := int64(chunkBytes)
	chunkCount := int((archiveBytes + chunkSize - 1) / chunkSize)
	if chunkCount < 1 || chunkCount > TransferMaxChunks {
		return clipboard.ErrItemTooLarge
	}
	transferHash := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d", itemSHA, archiveSHA, archiveBytes)))
	transferID := hex.EncodeToString(transferHash[:])
	if lanes < 1 {
		lanes = TransferDefaultLanes
	}
	var peerDirect []string
	if s.currentPreferredTransport() == "auto" {
		if binding, ok := s.currentPeerBinding(profileID); ok {
			peerDirect = binding.DirectHTTPEnds
		}
	}
	endpoints := transferEndpoints(endpoint, configuredEndpoints, peerDirect)
	if len(endpoints) == 0 {
		return network.ErrUnsafeEndpoint
	}
	if lanes > chunkCount {
		lanes = chunkCount
	}
	// Protect residential routers & interactive Remote Desktop traffic from SSH
	// TCP-over-TCP bufferbloat: when HTTP fallback rides an SSH loopback tunnel,
	// cap concurrency to 2 and engage adaptive delay-based pacing.
	sshBacked := allEndpointsLoopbackTunnel(endpoints)
	if sshBacked && lanes > 2 {
		lanes = 2
	}
	pacer := newAdaptiveTransferPacer(sshBacked)
	activeKind := HTTPTransportKind(endpoint)
	started := s.Clock()
	if s.meter != nil {
		s.meter.BeginTransfer(itemSHA, preview, "upload", activeKind, lanes, archiveBytes, chunkCount, started)
	}
	var sentBytes atomic.Int64
	var doneChunks atomic.Int32
	var completionAck atomic.Bool
	log.Printf("[clipboard-transfer] sha=%s start payload=%d archive=%d chunks=%d lanes=%d endpoints=%d transport=%s", itemSHA[:12], payloadBytes, archiveBytes, chunkCount, lanes, len(endpoints), activeKind)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	indexes := make(chan int)
	errCh := make(chan error, 1)
	var workers sync.WaitGroup
	for lane := 0; lane < lanes; lane++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			file, openErr := os.Open(archivePath)
			if openErr != nil {
				select {
				case errCh <- openErr:
				default:
				}
				cancel()
				return
			}
			defer func() { _ = file.Close() }()
			buffer := make([]byte, chunkSize)
			for index := range indexes {
				if err := s.bulkGate.Wait(ctx); err != nil {
					return
				}
				offset := int64(index) * chunkSize
				length := chunkSize
				if remaining := archiveBytes - offset; remaining < length {
					length = remaining
				}
				if length <= 0 {
					continue
				}
				data := buffer[:length]
				if _, readErr := file.ReadAt(data, offset); readErr != nil && readErr != io.EOF {
					select {
					case errCh <- readErr:
					default:
					}
					cancel()
					return
				}
				meta := TransferChunk{
					TransferID: transferID,
					ItemSHA:    itemSHA,
					ArchiveSHA: archiveSHA,
					ChunkIndex: index,
					ChunkCount: chunkCount,
					TotalBytes: archiveBytes,
				}
				sealed, sealErr := SealTransferChunk(key, meta, data)
				if sealErr != nil {
					select {
					case errCh <- sealErr:
					default:
					}
					cancel()
					return
				}
				meta.Sealed = sealed
				if err := s.laneLimiter.Acquire(ctx); err != nil {
					return
				}
				if err := pacer.Wait(ctx); err != nil {
					s.laneLimiter.Release()
					return
				}
				chunkStarted := time.Now()
				postErr := s.postTransferChunk(ctx, endpoints[index%len(endpoints)], endpoints, managementKey, meta)
				pacer.Observe(time.Since(chunkStarted), postErr == nil)
				s.laneLimiter.Release()
				if errors.Is(postErr, errTransferComplete) {
					completionAck.Store(true)
					cancel()
					return
				}
				if postErr != nil {
					select {
					case errCh <- postErr:
					default:
					}
					cancel()
					return
				}
				if s.meter != nil {
					tot := sentBytes.Add(length)
					done := int(doneChunks.Add(1))
					s.meter.RecordBytes(activeKind, length, tot, done, s.Clock())
				}
			}
		}()
	}
	for index := 0; index < chunkCount; index++ {
		select {
		case <-ctx.Done():
			close(indexes)
			workers.Wait()
			if completionAck.Load() {
				if s.meter != nil {
					s.meter.FinishTransfer(activeKind, archiveBytes, s.Clock().Sub(started), true, s.Clock())
				}
				return nil
			}
			var finalErr error
			select {
			case err := <-errCh:
				finalErr = err
			default:
				finalErr = ctx.Err()
			}
			if s.meter != nil {
				s.meter.FinishTransfer(activeKind, sentBytes.Load(), s.Clock().Sub(started), false, s.Clock())
			}
			return finalErr
		case indexes <- index:
		}
	}
	close(indexes)
	workers.Wait()
	if completionAck.Load() {
		if s.meter != nil {
			s.meter.FinishTransfer(activeKind, archiveBytes, s.Clock().Sub(started), true, s.Clock())
		}
		return nil
	}
	select {
	case err := <-errCh:
		if s.meter != nil {
			s.meter.FinishTransfer(activeKind, sentBytes.Load(), s.Clock().Sub(started), false, s.Clock())
		}
		return err
	default:
		if s.meter != nil {
			s.meter.FinishTransfer(activeKind, sentBytes.Load(), s.Clock().Sub(started), false, s.Clock())
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("transfer final verification acknowledgement missing")
	}
}

var errTransferComplete = errors.New("clipboard_transfer_complete")

func (s *Syncer) postTransferChunk(ctx context.Context, preferred string, endpoints []string, managementKey string, chunk TransferChunk) error {
	raw, err := json.Marshal(chunk)
	if err != nil {
		return err
	}
	if len(raw) > TransferMaxChunkBytes*2 {
		return clipboard.ErrItemTooLarge
	}
	attempts := []string{preferred}
	for _, candidate := range endpoints {
		if candidate != preferred {
			attempts = append(attempts, candidate)
		}
	}
	var lastErr error
	for _, endpoint := range attempts {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+syncPathPrefix+"/sync/transfers", bytes.NewReader(raw))
		if reqErr != nil {
			lastErr = reqErr
			continue
		}
		req.Header.Set("Authorization", "Bearer "+managementKey)
		req.Header.Set("Content-Type", "application/json")
		// Final chunk includes whole-archive verification and publication.
		client := *s.HTTPClient
		client.Timeout = 10 * time.Minute
		resp, doErr := client.Do(req)
		if doErr != nil {
			lastErr = doErr
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var ack struct {
				Complete bool `json:"complete"`
			}
			if json.Unmarshal(body, &ack) == nil && ack.Complete {
				return errTransferComplete
			}
			return fmt.Errorf("transfer completion acknowledgement invalid")
		}
		if resp.StatusCode == http.StatusAccepted {
			return nil
		}
		if resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusConflict {
			return clipboard.ErrContentRequestInactive
		}
		lastErr = fmt.Errorf("transfer chunk %d/%d failed: HTTP %d %s", chunk.ChunkIndex, chunk.ChunkCount, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("transfer chunk %d/%d failed", chunk.ChunkIndex, chunk.ChunkCount)
	}
	return lastErr
}

// transferEndpoints admits the explicitly selected profile endpoint plus any
// authenticated direct HTTP endpoints verified via peer-info/peer-pair with the
// same node identity. Unverified static alternates are never sent credentials.
func transferEndpoints(primary string, configured []string, verifiedPeerDirect []string) []string {
	primary = strings.TrimRight(strings.TrimSpace(primary), "/")
	if network.ValidateEndpoint(primary) != nil {
		return nil
	}
	seen := map[string]struct{}{primary: {}}
	out := []string{primary}
	for _, ep := range verifiedPeerDirect {
		trimmed := strings.TrimRight(strings.TrimSpace(ep), "/")
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		if network.ValidateEndpoint(trimmed) == nil {
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	if len(configured) > 0 || strings.TrimSpace(os.Getenv("AIH_CLIPBOARD_TRANSFER_ENDPOINTS")) != "" {
		log.Printf("[clipboard-transfer] unverified static alternate endpoints ignored; active verified endpoints=%d", len(out))
	}
	return out
}

func transferChunkBytesFromEnv() int {
	raw := strings.TrimSpace(os.Getenv("AIH_CLIPBOARD_TRANSFER_CHUNK_BYTES"))
	if raw == "" {
		return TransferChunkBytes
	}
	size, err := strconv.Atoi(raw)
	if err != nil || size < 256*1024 {
		return TransferChunkBytes
	}
	if size > TransferMaxChunkBytes {
		size = TransferMaxChunkBytes
	}
	return size
}
