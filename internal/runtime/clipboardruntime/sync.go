package clipboardruntime

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/core/network"
)

const (
	syncNonceBytes          = 12
	syncInterval            = 5 * time.Second
	syncClientBatchMaxBytes = 8 * 1024 * 1024  // client splits push batches at 6 MiB accumulated
	syncWireMaxBytes        = 20 * 1024 * 1024 // server request/response hard ceiling
	syncMaxRoundsPerPass    = 20
	syncHTTPTimeout         = 30 * time.Second
	syncStateLastSyncAtMs   = "lastSyncAtMs"
	syncStateLastError      = "lastError"
	syncPathPrefix          = "/v1/management/webui/clipboard"
)

var (
	ErrSyncDecryptFailed = errors.New("clipboard_sync_decrypt_failed")
	ErrSyncSHAMismatch   = errors.New("clipboard_sync_sha_mismatch")
	// ErrSyncTextEncoding marks legacy items whose bytes cannot round-trip through JSON.
	ErrSyncTextEncoding = errors.New("clipboard_sync_text_encoding")
)

// SyncPayload is the plaintext JSON encrypted inside SealedSyncItem.Sealed.
type SyncPayload struct {
	OriginID       string         `json:"originId"`
	Kind           clipboard.Kind `json:"kind"`
	MIME           string         `json:"mime"`
	Text           string         `json:"text,omitempty"`
	DataBase64     string         `json:"dataBase64,omitempty"`
	Files          []string       `json:"files,omitempty"`
	FileHashes     []string       `json:"fileHashes,omitempty"`
	PerceptualHash string         `json:"perceptualHash,omitempty"`
	Width          int            `json:"width,omitempty"`
	Height         int            `json:"height,omitempty"`
	SourceDevice   string         `json:"sourceDevice,omitempty"`
	SourceApp      string         `json:"sourceApp,omitempty"`
	CreatedAtMs    int64          `json:"createdAtMs"`
	// LastSeenAtMs preserves the source's recency order across devices; using
	// the receiver's sync-arrival time made backlog items look newer than a
	// just-copied file and pushed it out of the 200-row page window.
	LastSeenAtMs int64 `json:"lastSeenAtMs,omitempty"`
	// Lazy marks an index-only envelope; content is fetched on demand.
	Lazy              bool   `json:"lazy,omitempty"`
	Preview           string `json:"preview,omitempty"`
	ThumbnailBase64   string `json:"thumbnailBase64,omitempty"`
	ByteSize          int64  `json:"byteSize,omitempty"`
	FileArchiveBase64 string `json:"fileArchiveBase64,omitempty"`
}

// SealedSyncItem is one AES-256-GCM envelope on the wire: base64(nonce || ciphertext).
type SealedSyncItem struct {
	SHA256 string `json:"sha256"`
	Sealed string `json:"sealed"`
}

// SealSyncPayload encrypts payload with AES-256-GCM using a random 12-byte nonce and AAD=sha256Hex.
func SealSyncPayload(key []byte, sha256Hex string, payload SyncPayload) (SealedSyncItem, error) {
	if len(key) != clipboard.SyncKeyBytes {
		return SealedSyncItem{}, clipboard.ErrInvalidSyncKey
	}
	shaHex := strings.ToLower(strings.TrimSpace(sha256Hex))
	if shaHex == "" {
		return SealedSyncItem{}, clipboard.ErrInvalidInput
	}
	plaintext, err := json.Marshal(payload)
	if err != nil {
		return SealedSyncItem{}, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return SealedSyncItem{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return SealedSyncItem{}, err
	}
	nonce := make([]byte, syncNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return SealedSyncItem{}, err
	}
	// Seal appends ciphertext+tag to dst (nonce), yielding nonce||ciphertext.
	sealedBytes := gcm.Seal(nonce, nonce, plaintext, []byte(shaHex))
	return SealedSyncItem{
		SHA256: shaHex,
		Sealed: base64.StdEncoding.EncodeToString(sealedBytes),
	}, nil
}

// OpenSyncPayload decrypts an AES-256-GCM SealedSyncItem using AAD=item.SHA256.
func OpenSyncPayload(key []byte, item SealedSyncItem) (SyncPayload, error) {
	if len(key) != clipboard.SyncKeyBytes {
		return SyncPayload{}, clipboard.ErrInvalidSyncKey
	}
	shaHex := strings.ToLower(strings.TrimSpace(item.SHA256))
	if shaHex == "" || strings.TrimSpace(item.Sealed) == "" {
		return SyncPayload{}, ErrSyncDecryptFailed
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(item.Sealed))
	if err != nil {
		return SyncPayload{}, ErrSyncDecryptFailed
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return SyncPayload{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return SyncPayload{}, err
	}
	if len(raw) < syncNonceBytes+gcm.Overhead() {
		return SyncPayload{}, ErrSyncDecryptFailed
	}
	nonce := raw[:syncNonceBytes]
	ciphertext := raw[syncNonceBytes:]
	plaintext, err := gcm.Open(ciphertext[:0], nonce, ciphertext, []byte(shaHex))
	if err != nil {
		return SyncPayload{}, ErrSyncDecryptFailed
	}
	var payload SyncPayload
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		return SyncPayload{}, ErrSyncDecryptFailed
	}
	return payload, nil
}

// BuildMetadataPayload builds the index-only envelope: previews and thumbnails
// sync immediately, full text/image/file bytes wait for an activation request.
func BuildMetadataPayload(item clipboard.Item) (SyncPayload, error) {
	if !item.Kind.Valid() || !item.Materialized && item.Preview == "" && len(item.Files) == 0 {
		return SyncPayload{}, clipboard.ErrInvalidInput
	}
	payload := SyncPayload{
		OriginID:       item.ID,
		Kind:           item.Kind,
		MIME:           item.MIME,
		Width:          item.Width,
		Height:         item.Height,
		SourceDevice:   item.SourceDevice,
		SourceApp:      item.SourceApp,
		CreatedAtMs:    item.CreatedAtMs,
		LastSeenAtMs:   item.LastSeenAtMs,
		Lazy:           true,
		Preview:        item.Preview,
		ByteSize:       item.ByteSize,
		PerceptualHash: item.PerceptualHash,
	}
	if item.Kind == clipboard.KindFile {
		payload.Files = clipboard.FilterIgnoredClipboardFiles(item.Files)
		if len(payload.Files) == 0 {
			return SyncPayload{}, clipboard.ErrEmptyContent
		}
		if len(item.FileHashes) == len(payload.Files) {
			payload.FileHashes = append([]string(nil), item.FileHashes...)
		}
	}
	if item.Kind == clipboard.KindImage && len(item.Thumbnail) > 0 {
		payload.ThumbnailBase64 = base64.StdEncoding.EncodeToString(item.Thumbnail)
	}
	return payload, nil
}

// BuildSyncPayload constructs a SyncPayload from a persisted clipboard.Item, reading blobs if needed.
func BuildSyncPayload(ctx context.Context, service *clipboard.Service, item clipboard.Item) (SyncPayload, error) {
	payload := SyncPayload{
		OriginID:       item.ID,
		Kind:           item.Kind,
		MIME:           item.MIME,
		Width:          item.Width,
		Height:         item.Height,
		SourceDevice:   item.SourceDevice,
		SourceApp:      item.SourceApp,
		CreatedAtMs:    item.CreatedAtMs,
		LastSeenAtMs:   item.LastSeenAtMs,
		PerceptualHash: item.PerceptualHash,
	}
	switch item.Kind {
	case clipboard.KindFile:
		files := clipboard.FilterIgnoredClipboardFiles(item.Files)
		if len(files) == 0 {
			return SyncPayload{}, clipboard.ErrEmptyContent
		}
		// Hash exactly what the receiver will hash: raw trimmed/sorted paths,
		// never this host's filepath.Abs (a relay must not rewrite C:\ or / paths).
		normalized, canonical := clipboard.NormalizeSyncedFilePaths(files)
		if len(canonical) == 0 {
			return SyncPayload{}, clipboard.ErrEmptyContent
		}
		payload.Files = normalized
		payload.ByteSize = item.ByteSize
		if len(item.FileHashes) == len(normalized) {
			payload.FileHashes = append([]string(nil), item.FileHashes...)
		}
		archive, archiveErr := buildFileArchive(files)
		if archiveErr != nil {
			return SyncPayload{}, archiveErr
		}
		payload.FileArchiveBase64 = base64.StdEncoding.EncodeToString(archive)
	case clipboard.KindImage:
		content, err := service.ReadContentForItem(ctx, item)
		if err != nil {
			return SyncPayload{}, err
		}
		if len(content.Data) == 0 {
			return SyncPayload{}, clipboard.ErrEmptyContent
		}
		if len(content.Data) > clipboard.MaxImageBytes {
			return SyncPayload{}, clipboard.ErrItemTooLarge
		}
		payload.DataBase64 = base64.StdEncoding.EncodeToString(content.Data)
	default:
		text := item.Text
		if text == "" && item.BlobPath != "" {
			content, err := service.ReadContentForItem(ctx, item)
			if err != nil {
				return SyncPayload{}, err
			}
			if len(content.Data) > clipboard.MaxTextBytes {
				return SyncPayload{}, clipboard.ErrItemTooLarge
			}
			text = string(content.Data)
		}
		if len(text) == 0 {
			return SyncPayload{}, clipboard.ErrEmptyContent
		}
		if len([]byte(text)) > clipboard.MaxTextBytes {
			return SyncPayload{}, clipboard.ErrItemTooLarge
		}
		if !utf8.ValidString(text) {
			// JSON replaces invalid bytes with U+FFFD, so the sealed payload could
			// never satisfy its recorded SHA. Skip instead of pushing a mismatch.
			return SyncPayload{}, ErrSyncTextEncoding
		}
		payload.Text = text
	}
	return payload, nil
}

// VerifyAndDecodePayload verifies the decrypted payload's canonical SHA-256 against expectedSHA
// and converts it into a clipboard.IngestInput ready for Service.Ingest.
func VerifyAndDecodePayload(expectedSHA string, payload SyncPayload, syncedAtMs int64) (clipboard.IngestInput, error) {
	want := strings.ToLower(strings.TrimSpace(expectedSHA))
	if want == "" || !payload.Kind.Valid() {
		return clipboard.IngestInput{}, clipboard.ErrInvalidInput
	}
	input := clipboard.IngestInput{
		Kind:           payload.Kind,
		MIME:           payload.MIME,
		Width:          payload.Width,
		Height:         payload.Height,
		SourceDevice:   payload.SourceDevice,
		SourceApp:      payload.SourceApp,
		RemoteID:       payload.OriginID,
		PerceptualHash: payload.PerceptualHash,
		SyncedAtMs:     syncedAtMs,
		ObservedAtMs:   payloadObservedAt(payload, syncedAtMs),
	}
	switch payload.Kind {
	case clipboard.KindFile:
		if strings.TrimSpace(payload.FileArchiveBase64) != "" {
			raw, decodeErr := base64.StdEncoding.DecodeString(strings.TrimSpace(payload.FileArchiveBase64))
			if decodeErr != nil {
				return clipboard.IngestInput{}, ErrSyncDecryptFailed
			}
			files, archiveErr := materializedFilesFromArchive(raw)
			if archiveErr != nil {
				return clipboard.IngestInput{}, archiveErr
			}
			if len(files) == 0 {
				return clipboard.IngestInput{}, clipboard.ErrEmptyContent
			}
			input.FilePayload = files
			input.FileHashes = append([]string(nil), payload.FileHashes...)
			input.SHA256 = want
			return input, nil
		}
		normalized, canonical := clipboard.NormalizeSyncedFilePaths(payload.Files)
		if len(canonical) == 0 {
			return clipboard.IngestInput{}, clipboard.ErrEmptyContent
		}
		if len(canonical) > clipboard.MaxTextBytes {
			return clipboard.IngestInput{}, clipboard.ErrItemTooLarge
		}
		if sha256HexBytes(clipboard.FilePackageIdentity(normalized, payload.FileHashes, payload.ByteSize)) != want {
			return clipboard.IngestInput{}, ErrSyncSHAMismatch
		}
		input.Files = normalized
	case clipboard.KindImage:
		data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload.DataBase64))
		if err != nil || len(data) == 0 {
			return clipboard.IngestInput{}, clipboard.ErrEmptyContent
		}
		if len(data) > clipboard.MaxImageBytes {
			return clipboard.IngestInput{}, clipboard.ErrItemTooLarge
		}
		if sha256HexBytes(data) != want {
			canonicalSHA, err := clipboard.CanonicalImageSHA(data)
			if err != nil || canonicalSHA != want {
				return clipboard.IngestInput{}, ErrSyncSHAMismatch
			}
		}
		input.Data = data
	default:
		raw := []byte(payload.Text)
		if len(raw) == 0 {
			return clipboard.IngestInput{}, clipboard.ErrEmptyContent
		}
		if len(raw) > clipboard.MaxTextBytes {
			return clipboard.IngestInput{}, clipboard.ErrItemTooLarge
		}
		if sha256HexBytes(raw) != want {
			return clipboard.IngestInput{}, ErrSyncSHAMismatch
		}
		input.Text = payload.Text
	}
	return input, nil
}

func payloadObservedAt(payload SyncPayload, fallbackMs int64) int64 {
	if payload.LastSeenAtMs > 0 {
		return payload.LastSeenAtMs
	}
	if payload.CreatedAtMs > 0 {
		return payload.CreatedAtMs
	}
	return fallbackMs
}

// VerifyMetadata converts an index-only payload into a lazy IngestInput. The
// envelope itself is authenticated by AES-GCM; the SHA is the content id that
// the source will serve on demand.
func VerifyMetadata(expectedSHA string, payload SyncPayload, syncedAtMs int64, remoteSource string) (clipboard.IngestInput, error) {
	want := strings.ToLower(strings.TrimSpace(expectedSHA))
	if len(want) != 64 || !payload.Kind.Valid() {
		return clipboard.IngestInput{}, clipboard.ErrInvalidInput
	}
	var thumbnail []byte
	if strings.TrimSpace(payload.ThumbnailBase64) != "" {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload.ThumbnailBase64))
		if err != nil {
			return clipboard.IngestInput{}, clipboard.ErrInvalidInput
		}
		thumbnail = decoded
	}
	files := append([]string(nil), payload.Files...)
	preview := payload.Preview
	if preview == "" && len(files) > 0 {
		names := make([]string, 0, len(files))
		for _, file := range files {
			names = append(names, filepath.Base(file))
		}
		preview = strings.Join(names, ", ")
	}
	return clipboard.IngestInput{
		Kind:           payload.Kind,
		MIME:           payload.MIME,
		Lazy:           true,
		SHA256:         want,
		Preview:        preview,
		Thumbnail:      thumbnail,
		ByteSize:       payload.ByteSize,
		PerceptualHash: payload.PerceptualHash,
		Files:          files,
		FileHashes:     append([]string(nil), payload.FileHashes...),
		Width:          payload.Width,
		Height:         payload.Height,
		SourceDevice:   payload.SourceDevice,
		SourceApp:      payload.SourceApp,
		RemoteID:       payload.OriginID,
		SyncedAtMs:     syncedAtMs,
		ObservedAtMs:   payloadObservedAt(payload, syncedAtMs),
		RemoteSource:   remoteSource,
	}, nil
}

// buildFileArchive packs referenced files into a zip for on-demand transfer.
func buildFileArchive(files []string) ([]byte, error) {
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	var total, copiedTotal int64
	for _, raw := range files {
		path := strings.TrimSpace(raw)
		if path == "" || clipboard.IsIgnoredClipboardFile(path) {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		if info.Size() > 16*1024*1024 {
			continue
		}
		total += info.Size()
		if total > 32*1024*1024 {
			return nil, clipboard.ErrItemTooLarge
		}
		entry, err := writer.Create(filepath.Base(path))
		if err != nil {
			_ = writer.Close()
			return nil, err
		}
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		limit := min(int64(16*1024*1024), 32*1024*1024-copiedTotal)
		copied, copyErr := io.Copy(entry, io.LimitReader(file, limit+1))
		_ = file.Close()
		if copyErr != nil {
			_ = writer.Close()
			return nil, copyErr
		}
		if copied > limit {
			_ = writer.Close()
			return nil, clipboard.ErrItemTooLarge
		}
		copiedTotal += copied
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	if buffer.Len() == 0 {
		return nil, clipboard.ErrEmptyContent
	}
	return buffer.Bytes(), nil
}

func materializedFilesFromArchive(raw []byte) ([]clipboard.MaterializedFile, error) {
	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, err
	}
	files := make([]clipboard.MaterializedFile, 0, len(reader.File))
	var total int64
	for _, entry := range reader.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		if entry.UncompressedSize64 > 16*1024*1024 {
			continue
		}
		stream, err := entry.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(stream, 16*1024*1024))
		_ = stream.Close()
		if err != nil {
			return nil, err
		}
		total += int64(len(data))
		if total > 32*1024*1024 {
			return nil, clipboard.ErrItemTooLarge
		}
		files = append(files, clipboard.MaterializedFile{Name: entry.Name, Data: data})
	}
	return files, nil
}

// ProfileResolver resolves a control-plane server profile ID into its base endpoint and management key.
type ProfileResolver func(ctx context.Context, profileID string) (endpoint string, managementKey string, err error)

// Syncer synchronizes clipboard items with a configured remote AIH Server over AES-256-GCM envelopes.
type Syncer struct {
	Service        *clipboard.Service
	ResolveProfile ProfileResolver
	HTTPClient     *http.Client
	Clock          func() time.Time

	syncMu   sync.Mutex
	stateMu  sync.Mutex
	trigger  chan struct{}
	failures int
	nextTry  time.Time
	lastSync int64
	lastErr  string
	targetID string
	enabled  bool

	transferMu         sync.Mutex
	activeTransfers    map[string]struct{}
	bulkGate           *BulkGate
	transferLanes      int
	transferChunkBytes int
	transferEndpoints  []string
	laneLimiter        *LaneLimiter

	meter        *TransferMeter
	probeTarget  ProbeTarget
	probeLife    probeLifecycle
	probeMu      sync.Mutex
	fabricMu     sync.RWMutex
	fabric       FabricBridge
	resolveLabel func(context.Context, string) string
	peerBinding  *FabricPeerBinding
	lastProbeAt  time.Time
	httpRoutes   map[string]syncHTTPRoute
}

// NewSyncer constructs a Syncer with sensible defaults.
func NewSyncer(service *clipboard.Service, resolver ProfileResolver, client *http.Client, clock func() time.Time) *Syncer {
	if client == nil {
		client = &http.Client{
			Timeout: syncHTTPTimeout,
			// A 307/308 would replay the sync-key POST body; never follow.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	// Never follow redirects, including when a caller supplies a shared client.
	isolatedClient := *client
	isolatedClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client = &isolatedClient
	if clock == nil {
		clock = time.Now
	}
	lanes := transferLanesFromEnv()
	chunkBytes := transferChunkBytesFromEnv()
	return &Syncer{
		Service:            service,
		ResolveProfile:     resolver,
		HTTPClient:         client,
		Clock:              clock,
		trigger:            make(chan struct{}, 1),
		activeTransfers:    make(map[string]struct{}),
		bulkGate:           &BulkGate{},
		transferLanes:      lanes,
		transferChunkBytes: chunkBytes,
		laneLimiter:        NewLaneLimiter(lanes),
		meter:              NewTransferMeter(),
	}
}

// Trigger requests an immediate background sync pass (non-blocking).
func (s *Syncer) Trigger() {
	if s == nil {
		return
	}
	select {
	case s.trigger <- struct{}{}:
	default:
	}
}

// Status returns the latest observed sync runtime state.
func (s *Syncer) Status() clipboard.SyncStatus {
	if s == nil {
		return clipboard.SyncStatus{}
	}
	s.stateMu.Lock()
	st := clipboard.SyncStatus{
		Enabled:         s.enabled,
		TargetProfileID: s.targetID,
		LastSyncAtMs:    s.lastSync,
		LastError:       s.lastErr,
	}
	s.stateMu.Unlock()
	if s.meter != nil {
		st.TargetProfileName, st.TargetEndpoint = s.meter.TargetMeta()
		snap := s.meter.Snapshot(s.Clock())
		if snap != nil {
			st.ActiveTransport = snap.ActiveTransport
			st.CurrentBps = snap.CurrentBps
		}
	}
	return st
}

// Run executes an initial sync check on start, then loops every 5s or on Trigger until ctx is canceled.
func (s *Syncer) Run(ctx context.Context) {
	if s == nil || s.Service == nil || ctx == nil {
		return
	}
	_ = s.SyncOnce(ctx)

	ticker := time.NewTicker(syncInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.trigger:
			_ = s.SyncOnce(ctx)
		case <-ticker.C:
			if s.inBackoff() {
				continue
			}
			_ = s.SyncOnce(ctx)
		}
	}
}

// SyncOnce runs one sync pass using persisted settings (no-op when disabled or target empty).
func (s *Syncer) SyncOnce(ctx context.Context) error {
	if s == nil || s.Service == nil {
		return nil
	}
	settings, err := s.Service.GetSettings(ctx)
	if err != nil {
		return err
	}
	s.applyTransferSettings(settings)
	target := strings.TrimSpace(settings.SyncTargetProfileID)
	s.stateMu.Lock()
	s.enabled = settings.SyncEnabled
	s.targetID = target
	s.stateMu.Unlock()

	if !settings.SyncEnabled || target == "" {
		return nil
	}
	return s.SyncTarget(ctx, target)
}

// SyncTarget performs one full key-pair + push + pull cycle against profileID, serialized via syncMu.
func (s *Syncer) SyncTarget(ctx context.Context, profileID string) error {
	if s == nil || s.Service == nil || s.ResolveProfile == nil {
		return errors.New("clipboard_syncer_unconfigured")
	}
	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		return errors.New("clipboard_sync_target_required")
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	err := s.runSyncLocked(ctx, profileID)
	now := s.Clock()
	if err != nil {
		s.recordFailure(ctx, now, err)
		return err
	}
	s.recordSuccess(ctx, now)
	return nil
}

func (s *Syncer) runSyncLocked(ctx context.Context, profileID string) error {
	// Pin the entire pass, including delayed content requests, to the original
	// target. A CLI-only syncer has no probe observer or alternate routes.
	s.fabricMu.RLock()
	target := s.probeTarget
	s.fabricMu.RUnlock()
	settings, err := s.Service.GetSettings(ctx)
	if err != nil {
		return err
	}
	if target.revision == 0 {
		target.profileID, target.preferred = profileID, settings.PreferredTransport
	} else if target.profileID != profileID || !target.matches(settings) {
		return ErrProbeChanged
	}
	s.applyTransferSettings(settings)
	endpoint, mgmtKey, err := s.ResolveProfile(ctx, profileID)
	if err != nil {
		return err
	}
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if endpoint == "" || strings.TrimSpace(mgmtKey) == "" {
		return errors.New("clipboard_sync_profile_incomplete")
	}

	if err := network.ValidateEndpoint(endpoint); err != nil {
		return err
	}
	profileName := ""
	s.fabricMu.RLock()
	labelFn := s.resolveLabel
	s.fabricMu.RUnlock()
	if labelFn != nil {
		profileName = labelFn(ctx, profileID)
	}
	s.fabricMu.RLock()
	if !target.SameRevision(s.probeTarget) {
		s.fabricMu.RUnlock()
		return ErrProbeChanged
	}
	s.meter.SetPreferences(profileName, endpoint, target.preferred, settings.TransferLanes)
	s.fabricMu.RUnlock()

	localKey, localFP, err := s.Service.EnsureSyncKey(ctx)
	if err != nil {
		return err
	}
	pairStarted := s.Clock()
	activeKey, err := s.pairSyncKey(ctx, endpoint, mgmtKey, localKey, localFP)
	if err != nil {
		return err
	}
	primaryRTTMs := maxInt64Sync(1, s.Clock().Sub(pairStarted).Milliseconds())
	s.syncPeerAndProbe(target, profileName, endpoint, mgmtKey, primaryRTTMs)

	// Metadata and explicitly activated content are interactive traffic: pause
	// bulk file chunks while they use the link, then let the bulk workers resume.
	s.bulkGate.BeginPriority()
	pushErr := s.pushUnsynced(ctx, endpoint, mgmtKey, activeKey)
	s.bulkGate.EndPriority()
	if pushErr != nil {
		return pushErr
	}
	s.bulkGate.BeginPriority()
	serveErr := s.serveContentRequests(ctx, target, endpoint, mgmtKey, activeKey)
	s.bulkGate.EndPriority()
	if serveErr != nil {
		log.Printf("[clipboard-sync] serve content requests: %v", serveErr)
	}
	if err := s.pullRemote(ctx, endpoint, mgmtKey, profileID, activeKey); err != nil {
		return err
	}
	return nil
}

func (s *Syncer) pairSyncKey(ctx context.Context, endpoint, mgmtKey string, localKey []byte, localFP string) ([]byte, error) {
	keyURL := endpoint + syncPathPrefix + "/sync/key"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, keyURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+mgmtKey)

	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK:
		var body struct {
			Key         string `json:"key"`
			Fingerprint string `json:"fingerprint"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body); err != nil {
			return nil, fmt.Errorf("decode target sync key: %w", err)
		}
		targetKey, err := decodeSyncKeyBase64(body.Key)
		if err != nil {
			return nil, err
		}
		if subtle.ConstantTimeCompare(targetKey, localKey) != 1 {
			adoptedFP, err := s.Service.AdoptSyncKey(ctx, targetKey)
			if err != nil {
				return nil, err
			}
			log.Printf("[clipboard-sync] adopted target sync key fingerprint=%s (previous=%s)", adoptedFP, localFP)
		}
		return targetKey, nil

	case http.StatusNotFound:
		// Target has no sync key yet: upload local key.
		payloadBytes, err := json.Marshal(map[string]string{
			"key": base64.StdEncoding.EncodeToString(localKey),
		})
		if err != nil {
			return nil, err
		}
		postReq, err := http.NewRequestWithContext(ctx, http.MethodPost, keyURL, bytes.NewReader(payloadBytes))
		if err != nil {
			return nil, err
		}
		postReq.Header.Set("Authorization", "Bearer "+mgmtKey)
		postReq.Header.Set("Content-Type", "application/json")

		postResp, err := s.HTTPClient.Do(postReq)
		if err != nil {
			return nil, err
		}
		defer func() { _ = postResp.Body.Close() }()

		switch postResp.StatusCode {
		case http.StatusOK, http.StatusCreated:
			return localKey, nil
		case http.StatusConflict:
			var conflict struct {
				Key         string `json:"key"`
				Fingerprint string `json:"fingerprint"`
			}
			if err := json.NewDecoder(io.LimitReader(postResp.Body, 4096)).Decode(&conflict); err != nil {
				return nil, fmt.Errorf("decode target sync key conflict: %w", err)
			}
			targetKey, err := decodeSyncKeyBase64(conflict.Key)
			if err != nil {
				return nil, err
			}
			adoptedFP, err := s.Service.AdoptSyncKey(ctx, targetKey)
			if err != nil {
				return nil, err
			}
			log.Printf("[clipboard-sync] sync key conflict; adopted target fingerprint=%s (previous=%s)", adoptedFP, localFP)
			return targetKey, nil
		default:
			return nil, fmt.Errorf("push sync key failed: HTTP %d", postResp.StatusCode)
		}

	default:
		return nil, fmt.Errorf("fetch target sync key failed: HTTP %d", resp.StatusCode)
	}
}

func (s *Syncer) pushUnsynced(ctx context.Context, endpoint, mgmtKey string, key []byte) error {
	itemsURL := endpoint + syncPathPrefix + "/sync/items"
	for round := 0; round < syncMaxRoundsPerPass; round++ {
		unsynced, err := s.Service.ListUnsynced(ctx, clipboard.SyncBatchMaxItems)
		if err != nil {
			return err
		}
		if len(unsynced) == 0 {
			return nil
		}

		type pendingEntry struct {
			id      string
			sealed  SealedSyncItem
			estSize int
		}
		entries := make([]pendingEntry, 0, len(unsynced))
		unbuildableIDs := make([]string, 0)
		for _, item := range unsynced {
			payload, buildErr := BuildMetadataPayload(item)
			if buildErr != nil {
				// Item cannot be synced (e.g. >1 MiB text or missing blob); skip without stalling.
				unbuildableIDs = append(unbuildableIDs, item.ID)
				continue
			}
			sealed, sealErr := SealSyncPayload(key, item.SHA256, payload)
			if sealErr != nil {
				return sealErr
			}
			estSize := len(sealed.SHA256) + len(sealed.Sealed) + 40
			if estSize > syncWireMaxBytes-1024 {
				unbuildableIDs = append(unbuildableIDs, item.ID)
				continue
			}
			entries = append(entries, pendingEntry{id: item.ID, sealed: sealed, estSize: estSize})
		}

		nowMs := s.Clock().UnixMilli()
		if len(unbuildableIDs) > 0 {
			_ = s.Service.MarkSynced(ctx, unbuildableIDs, nowMs)
		}

		// Split entries by accumulated 6 MiB and max 50 items per request.
		idx := 0
		for idx < len(entries) {
			batchSealed := make([]SealedSyncItem, 0, clipboard.SyncBatchMaxItems)
			batchIDs := make([]string, 0, clipboard.SyncBatchMaxItems)
			accBytes := 32
			for idx < len(entries) && len(batchSealed) < clipboard.SyncBatchMaxItems {
				e := entries[idx]
				if len(batchSealed) > 0 && accBytes+e.estSize > syncClientBatchMaxBytes {
					break
				}
				batchSealed = append(batchSealed, e.sealed)
				batchIDs = append(batchIDs, e.id)
				accBytes += e.estSize
				idx++
			}
			if err := s.postSyncBatch(ctx, itemsURL, mgmtKey, batchSealed); err != nil {
				return err
			}
			if err := s.Service.MarkSynced(ctx, batchIDs, s.Clock().UnixMilli()); err != nil {
				return err
			}
		}

		if len(unsynced) < clipboard.SyncBatchMaxItems {
			return nil
		}
	}
	return nil
}

// syncResponseError preserves the remote error code/message so sync failures stay
// diagnosable without reading the other server's logs.
func syncResponseError(prefix string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	detail := strings.TrimSpace(string(body))
	var payload struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &payload) == nil && payload.Error.Code != "" {
		detail = payload.Error.Code
		if payload.Error.Message != "" {
			detail += ": " + payload.Error.Message
		}
	}
	if detail == "" {
		return fmt.Errorf("%s: HTTP %d", prefix, resp.StatusCode)
	}
	return fmt.Errorf("%s: HTTP %d %s", prefix, resp.StatusCode, detail)
}

func (s *Syncer) postSyncBatch(ctx context.Context, itemsURL, mgmtKey string, batch []SealedSyncItem) error {
	raw, err := json.Marshal(map[string]any{"items": batch})
	if err != nil {
		return err
	}
	if len(raw) > syncWireMaxBytes {
		return clipboard.ErrItemTooLarge
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, itemsURL, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+mgmtKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return syncResponseError("push sync items failed", resp)
	}
	if s.meter != nil && len(raw) > 0 {
		kind := HTTPTransportKind(itemsURL)
		now := s.Clock()
		s.meter.RecordHTTPBytes(kind, int64(len(raw)), now)

	}
	var out struct {
		IDs map[string]string `json:"ids"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return fmt.Errorf("decode push sync response: %w", err)
	}
	return nil
}

// serveContentRequests asks the peer which stubs were activated, then pushes
// only those full payloads. This keeps the normal sync pass index-only and
// works with one-way reachability (source -> target).
func (s *Syncer) serveContentRequests(ctx context.Context, target ProbeTarget, endpoint, mgmtKey string, key []byte) error {
	requestURL := endpoint + syncPathPrefix + "/sync/requests?limit=50"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+mgmtKey)
	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var body struct {
		SHAs     []string                   `json:"shas"`
		Requests []clipboard.ContentRequest `json:"requests"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return err
	}
	requestTimes := make(map[string]int64, len(body.Requests))
	for _, request := range body.Requests {
		requestTimes[request.SHA256] = request.RequestedAtMs
	}
	for _, sha := range body.SHAs {
		item, found, err := s.Service.GetBySHA(ctx, sha)
		if err != nil || !found || !item.Materialized {
			continue
		}
		if item.Kind == clipboard.KindFile && (ShouldChunkFilePackage(item.Files) || isExplicitFabricTransport(target.preferred)) {
			s.startChunkedTransfer(target, endpoint, mgmtKey, key, item, requestTimes[sha])
			continue
		}
		// Fast-path small text items over Network Fabric QUIC/LAN P2P when paired & reachable.
		if (item.Kind == clipboard.KindText || item.Kind == clipboard.KindLink) && s.trySendTextViaFabric(ctx, target, item) {
			continue
		}
		payload, err := BuildSyncPayload(ctx, s.Service, item)
		if err != nil {
			continue
		}
		sealed, err := SealSyncPayload(key, item.SHA256, payload)
		if err != nil {
			continue
		}
		route, routeErr := s.selectHTTPRoute(target, endpoint, mgmtKey)
		if routeErr != nil {
			log.Printf("[clipboard-sync] selected content route: %v", routeErr)
			continue
		}
		started := s.Clock()
		if err := s.postSyncBatch(ctx, route.endpoint+syncPathPrefix+"/sync/items", route.managementKey, []SealedSyncItem{sealed}); err != nil {
			log.Printf("[clipboard-sync] push requested content sha=%s: %v", sha, err)
		} else if s.meter != nil {
			s.meter.RecordContentReceipt(route.kind, item.ByteSize, s.Clock().Sub(started), s.Clock())
		}
	}
	return nil
}

func (s *Syncer) trySendTextViaFabric(ctx context.Context, target ProbeTarget, item clipboard.Item) bool {
	s.fabricMu.RLock()
	bridge := s.fabric
	s.fabricMu.RUnlock()
	if bridge == nil {
		return false
	}
	binding, ok := s.currentPeerBinding(target)
	if !ok || !binding.Paired {
		return false
	}
	started := s.Clock()
	transport, _, _, err := bridge.SendTextViaFabric(ctx, binding, item.ID, target.preferred)
	if err != nil {
		return false
	}
	if s.meter != nil && item.ByteSize > 0 {
		now := s.Clock()
		s.meter.RecordBytes(transport, item.ByteSize, 0, 0, now)
		s.meter.RecordContentReceipt(transport, item.ByteSize, now.Sub(started), now)
	}
	return true
}

func (s *Syncer) pullRemote(ctx context.Context, endpoint, mgmtKey, profileID string, key []byte) error {
	cursorKey := "cursor." + profileID
	var sinceMs int64
	if rawCursor, ok, err := s.Service.GetSyncState(ctx, cursorKey); err == nil && ok {
		if parsed, parseErr := strconv.ParseInt(strings.TrimSpace(rawCursor), 10, 64); parseErr == nil && parsed > 0 {
			sinceMs = parsed
		}
	}

	for round := 0; round < syncMaxRoundsPerPass; round++ {
		pullURL := fmt.Sprintf("%s%s/sync/items?since=%d&limit=%d",
			endpoint, syncPathPrefix, sinceMs, clipboard.SyncBatchMaxItems)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, pullURL, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+mgmtKey)

		resp, err := s.HTTPClient.Do(req)
		if err != nil {
			return err
		}
		var pulled struct {
			Items  []SealedSyncItem `json:"items"`
			Cursor int64            `json:"cursor"`
		}
		decodeErr := func() error {
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("pull sync items failed: HTTP %d", resp.StatusCode)
			}
			return json.NewDecoder(io.LimitReader(resp.Body, syncWireMaxBytes)).Decode(&pulled)
		}()
		if decodeErr != nil {
			return decodeErr
		}
		if len(pulled.Items) == 0 {
			// The server may skip unbuildable rows yet still advance the cursor;
			// persist it and keep paging instead of livelocking on the same since.
			if pulled.Cursor > sinceMs {
				if err := s.Service.SetSyncState(ctx, cursorKey, strconv.FormatInt(pulled.Cursor, 10)); err != nil {
					return err
				}
				sinceMs = pulled.Cursor
				continue
			}
			return nil
		}

		nowMs := s.Clock().UnixMilli()
		for _, sealed := range pulled.Items {
			payload, openErr := OpenSyncPayload(key, sealed)
			if openErr != nil {
				// One corrupt envelope must not block every later item.
				log.Printf("[clipboard-sync] skip unreadable item sha=%s: %v", sealed.SHA256, openErr)
				continue
			}
			var input clipboard.IngestInput
			var verifyErr error
			if payload.Lazy {
				input, verifyErr = VerifyMetadata(sealed.SHA256, payload, nowMs, profileID)
			} else {
				input, verifyErr = VerifyAndDecodePayload(sealed.SHA256, payload, nowMs)
			}
			if verifyErr != nil {
				log.Printf("[clipboard-sync] skip mismatched item sha=%s: %v", sealed.SHA256, verifyErr)
				continue
			}
			if _, ingestErr := s.Service.Ingest(ctx, input); ingestErr != nil {
				if errors.Is(ingestErr, clipboard.ErrItemTooLarge) || errors.Is(ingestErr, clipboard.ErrEmptyContent) {
					continue
				}
				return ingestErr
			}
		}

		if pulled.Cursor > sinceMs {
			if err := s.Service.SetSyncState(ctx, cursorKey, strconv.FormatInt(pulled.Cursor, 10)); err != nil {
				return err
			}
			sinceMs = pulled.Cursor
		} else {
			return nil
		}
		// Keep paging even when a page is short: the server can break on its byte
		// budget before reaching the item limit, and more rows may follow.
	}
	return nil
}

func (s *Syncer) inBackoff() bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.nextTry.IsZero() {
		return false
	}
	return s.Clock().Before(s.nextTry)
}

func (s *Syncer) recordSuccess(ctx context.Context, now time.Time) {
	nowMs := now.UnixMilli()
	s.stateMu.Lock()
	s.failures = 0
	s.nextTry = time.Time{}
	s.lastSync = nowMs
	s.lastErr = ""
	s.stateMu.Unlock()

	_ = s.Service.SetSyncState(ctx, syncStateLastSyncAtMs, strconv.FormatInt(nowMs, 10))
	_ = s.Service.SetSyncState(ctx, syncStateLastError, "")
}

func (s *Syncer) recordFailure(ctx context.Context, now time.Time, err error) {
	msg := sanitizeErrorMessage(err)
	s.stateMu.Lock()
	s.failures++
	var backoff time.Duration
	switch s.failures {
	case 1:
		backoff = 5 * time.Second
	case 2:
		backoff = 30 * time.Second
	default:
		backoff = 2 * time.Minute
	}
	s.nextTry = now.Add(backoff)
	s.lastErr = msg
	s.stateMu.Unlock()

	_ = s.Service.SetSyncState(ctx, syncStateLastError, msg)
}

func decodeSyncKeyBase64(raw string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil || len(key) != clipboard.SyncKeyBytes {
		return nil, clipboard.ErrInvalidSyncKey
	}
	return key, nil
}

func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func canonicalizeFilesForSync(files []string) ([]byte, []string, error) {
	seen := make(map[string]struct{}, len(files))
	out := make([]string, 0, len(files))
	for _, raw := range files {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		abs, err := filepath.Abs(trimmed)
		if err != nil {
			return nil, nil, err
		}
		abs = filepath.Clean(abs)
		if _, dup := seen[abs]; dup {
			continue
		}
		seen[abs] = struct{}{}
		out = append(out, abs)
	}
	sort.Strings(out)
	return []byte(strings.Join(out, "\n")), out, nil
}

// sanitizeErrorMessage avoids leaking credentials in URLs or headers into persisted sync state.
func sanitizeErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return fmt.Sprintf("%s: %v", urlErr.Op, urlErr.Err)
	}
	return err.Error()
}
