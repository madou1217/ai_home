package networkidentity

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"strings"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// The first 15 append records keep their exact historic JSON encoding.
// Larger directories use fixed-width, canonical v2 records. PreviousDigest
// and DeltaCounts are reconstructed losslessly from the preceding commitment
// and Source.Counts; the generation commitment itself is unchanged.
// Old readers reject the non-JSON log rather than misinterpreting it.
const segmentLegacyAppendLimit = 15
const segmentDirectoryPrefix = "v2:"
const segmentDirectoryRecordBytes = 8 + 4 + 5*4 + 4 + 1 + 5*32
const segmentDirectoryLogBytes = 16384

func encodeSegmentDirectory(log []wire.HistorySegmentGeneration) (string, error) {
	if len(log) == 0 {
		return "", nil
	}
	if len(log) >= segmentAppendGenerationLimit {
		return "", ErrHistorySegments
	}
	if len(log) <= segmentLegacyAppendLimit {
		b, e := json.Marshal(log)
		if e != nil {
			return "", e
		}
		if len(b) > segmentDirectoryLogBytes {
			return "", ErrHistorySegments
		}
		return string(b), nil
	}
	raw := make([]byte, len(log)*segmentDirectoryRecordBytes)
	for i, g := range log {
		r := g.Source
		if !boundedRolloverRecord(r) || r.Bytes > 1<<32-1 || g.DeltaBytes <= 0 || g.DeltaBytes >= r.Bytes || g.DeltaCounts != r.Counts {
			return "", ErrHistorySegments
		}
		b := raw[i*segmentDirectoryRecordBytes:][:segmentDirectoryRecordBytes]
		binary.BigEndian.PutUint64(b, uint64(r.Revision))
		binary.BigEndian.PutUint32(b[8:], uint32(r.Bytes))
		for j, n := range r.Counts {
			binary.BigEndian.PutUint32(b[12+4*j:], uint32(n))
		}
		binary.BigEndian.PutUint32(b[32:], uint32(g.DeltaBytes))
		switch r.PublicationMode {
		case "sqlite-extra-unix-directory-sync":
			b[36] = 1
		case "sqlite-extra-windows-directory-sync-unproven":
			b[36] = 2
		default:
			return "", ErrHistorySegments
		}
		for j, d := range []string{r.CheckpointDigest, r.Digest, g.ManifestDigest, g.DeltaDigest, g.Digest} {
			if !wire.ValidBackupDigest(d) {
				return "", ErrHistorySegments
			}
			if _, e := hex.Decode(b[37+32*j:37+32*(j+1)], []byte(d)); e != nil {
				return "", ErrHistorySegments
			}
		}
	}
	encoded := segmentDirectoryPrefix + base64.RawStdEncoding.EncodeToString(raw)
	if len(encoded) > segmentDirectoryLogBytes {
		return "", ErrHistorySegments
	}
	return encoded, nil
}

func decodeSegmentDirectory(encoded, initial string) ([]wire.HistorySegmentGeneration, error) {
	if encoded == "" {
		return nil, nil
	}
	if len(encoded) > segmentDirectoryLogBytes {
		return nil, ErrHistorySegments
	}
	var log []wire.HistorySegmentGeneration
	if !strings.HasPrefix(encoded, segmentDirectoryPrefix) {
		if json.Unmarshal([]byte(encoded), &log) != nil || len(log) == 0 || len(log) > segmentLegacyAppendLimit {
			return nil, ErrHistorySegments
		}
	} else {
		raw, e := base64.RawStdEncoding.Strict().DecodeString(strings.TrimPrefix(encoded, segmentDirectoryPrefix))
		if e != nil || len(raw)%segmentDirectoryRecordBytes != 0 {
			return nil, ErrHistorySegments
		}
		n := len(raw) / segmentDirectoryRecordBytes
		if n <= segmentLegacyAppendLimit || n >= segmentAppendGenerationLimit {
			return nil, ErrHistorySegments
		}
		log = make([]wire.HistorySegmentGeneration, n)
		previous := initial
		for i := range log {
			b := raw[i*segmentDirectoryRecordBytes:][:segmentDirectoryRecordBytes]
			r := wire.MetadataArchiveRecord{Version: 1, Revision: int64(binary.BigEndian.Uint64(b)), Bytes: int64(binary.BigEndian.Uint32(b[8:]))}
			for j := range r.Counts {
				r.Counts[j] = int64(binary.BigEndian.Uint32(b[12+4*j:]))
			}
			switch b[36] {
			case 1:
				r.PublicationMode = "sqlite-extra-unix-directory-sync"
			case 2:
				r.PublicationMode = "sqlite-extra-windows-directory-sync-unproven"
			default:
				return nil, ErrHistorySegments
			}
			digest := func(j int) string { return hex.EncodeToString(b[37+32*j : 37+32*(j+1)]) }
			r.CheckpointDigest, r.Digest = digest(0), digest(1)
			log[i] = wire.HistorySegmentGeneration{Source: r, ManifestDigest: digest(2), PreviousDigest: previous, DeltaCounts: r.Counts, DeltaBytes: int64(binary.BigEndian.Uint32(b[32:])), DeltaDigest: digest(3), Digest: digest(4)}
			previous = log[i].Digest
		}
	}
	// Reject alternate encodings, including whitespace/padding and v2 for a
	// legacy-length directory. The caller also validates every semantic field.
	canonical, e := encodeSegmentDirectory(log)
	if e != nil || canonical != encoded {
		return nil, ErrHistorySegments
	}
	return log, nil
}
