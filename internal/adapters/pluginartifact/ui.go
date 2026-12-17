package pluginartifact

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	plugincontract "github.com/madou1217/ai_home/contracts/plugins"
	"github.com/madou1217/ai_home/internal/adapters/plugintrust"
	"github.com/madou1217/ai_home/internal/pluginerr"
)

const MaxViewBytes = 4 << 20

// The file table is part of the signed payload. Legacy ui declarations without
// a matching entry do not opt in and never receive browser calls.
func uiEntries(manifest map[string]any) map[string]string {
	result := make(map[string]string)
	entries, _ := manifest["contributes"].([]any)
	for _, item := range entries {
		c, _ := item.(map[string]any)
		if id, ok := c["id"].(string); ok && c["capability"] == "ui" {
			result["ui/"+id+"/main.js"] = id
		}
	}
	return result
}

func hasUIBundle(manifest map[string]any, files []any) bool {
	names := uiEntries(manifest)
	if len(names) == 0 {
		return false
	}
	for _, item := range files {
		f, _ := item.(map[string]any)
		name, _ := f["path"].(string)
		if names[name] != "" {
			return true
		}
	}
	return false
}

// VerifiedViews carries immutable, bounded bytes, never a caller-controlled path.
type VerifiedViews struct {
	KeyID, Publisher string
	Grant            string
	Entries          map[string][]ViewAsset
}

type ViewAsset struct {
	Name    string `json:"name"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Content string `json:"-"`
}

func (v VerifiedViews) Trusted(home string) bool {
	store, err := plugintrust.NewTrustStore(home)
	if err != nil {
		return false
	}
	keys, err := store.ReadRecords()
	key, ok := keys[v.KeyID]
	return err == nil && ok && key.Active && v.Publisher != "" && v.Grant != "" &&
		key.Fingerprint == v.Publisher && plugintrust.Grant(key) == v.Grant
}

// UIArtifactOptIn reads the file table from an artifact whose digest matches
// the installed record. Legacy ui declarations without a signed main.js entry
// do not opt in and must not be forced through strict extraction checks.
func UIArtifactOptIn(home, digest, artifact, directory string) (bool, error) {
	if home == "" || !sha256Pattern.MatchString(digest) {
		return false, pluginerr.New(codePackageDigestInvalid, "invalid installed plugin artifact")
	}
	expectedArtifact := filepath.Join(home, "plugins", "accepted", digest+".aih-plugin")
	expectedDirectory := filepath.Join(home, "plugins", "extracted", digest)
	if filepath.Clean(artifact) != expectedArtifact || filepath.Clean(directory) != expectedDirectory {
		return false, pluginerr.New(codePackagePathInvalid, "installed plugin artifact path mismatch")
	}
	info, err := os.Lstat(artifact)
	if err != nil || !info.Mode().IsRegular() {
		return false, pluginerr.New(codePackageMissing, "plugin artifact unavailable")
	}
	if info.Size() > plugincontract.MaxPackageBytes {
		return false, pluginerr.New(codePackageBytesLimit, "plugin artifact too large")
	}
	file, err := os.Open(artifact)
	if err != nil {
		return false, err
	}
	defer file.Close()
	actual, hashErr := sha256Range(file, 0, info.Size())
	if hashErr != nil || actual != digest {
		return false, pluginerr.New(codePackageDigestMismatch, "plugin artifact digest mismatch")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return false, err
	}
	header := make([]byte, headerBytes)
	if _, err := io.ReadFull(file, header); err != nil || string(header[:len(Magic)]) != Magic {
		return false, pluginerr.New(codePackageMagicInvalid, "不是 AIH 插件包")
	}
	metadataBytes := binary.BigEndian.Uint32(header[len(Magic):])
	if metadataBytes == 0 || int64(metadataBytes) > plugincontract.MaxPackageMetadataBytes {
		return false, pluginerr.New(codePackageMetadataLimit, "")
	}
	buffer := make([]byte, metadataBytes)
	if _, err := io.ReadFull(file, buffer); err != nil {
		return false, pluginerr.New(codePackageTruncated, "")
	}
	decoder := json.NewDecoder(bytes.NewReader(buffer))
	decoder.UseNumber()
	var metadata any
	if err := decoder.Decode(&metadata); err != nil {
		return false, pluginerr.New(codePackageMetadataInvalid, "")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return false, pluginerr.New(codePackageMetadataInvalid, "")
	}
	object, ok := metadata.(map[string]any)
	if !ok {
		return false, pluginerr.New(codePackageMetadataInvalid, "")
	}
	formatVersion, hasVersion := numberValue(object["formatVersion"])
	if !hasVersion || formatVersion != 1 {
		return false, pluginerr.New(codePackageMetadataInvalid, "")
	}
	files, isArray := object["files"].([]any)
	if !isArray || len(files) > plugincontract.MaxPackageFiles {
		return false, pluginerr.New(codePackageMetadataInvalid, "")
	}
	manifest, ok := object["manifest"].(map[string]any)
	if !ok {
		return false, pluginerr.New(codePackageMetadataInvalid, "")
	}
	return hasUIBundle(manifest, files), nil
}

// VerifyInstalledViews also establishes publisher identity for opted-in
// process state. Pin the exact key material used by signature verification.
func VerifyInstalledViews(home, digest, artifact, directory string, manifest map[string]any, options AcceptOptions) (VerifiedViews, error) {
	store, err := plugintrust.NewTrustStore(home)
	if err != nil {
		return VerifiedViews{}, err
	}
	records, err := store.ReadRecords()
	if err != nil {
		return VerifiedViews{}, err
	}
	options.TrustedKeys = make(map[string]string, len(records))
	for id, record := range records {
		if record.Active {
			options.TrustedKeys[id] = record.PublicKeyPEM
		}
	}
	options.AllowUntrusted = false
	checked, err := verifyInstalledArtifact(home, digest, artifact, directory, manifest, options)
	if err != nil {
		return VerifiedViews{}, err
	}
	if checked.signature.Status != "signed" {
		return VerifiedViews{}, nil
	}
	keyID := checked.signature.KeyID
	record, ok := records[keyID]
	if !ok || !record.Active {
		return VerifiedViews{}, pluginerr.New("plugin_signature_key_revoked", "插件签名公钥已失效")
	}
	views := VerifiedViews{KeyID: keyID, Publisher: plugintrust.Fingerprint(record.PublicKeyPEM),
		Grant: plugintrust.Grant(record), Entries: make(map[string][]ViewAsset)}
	files := make(map[string]fileRecord, len(checked.files))
	for _, file := range checked.files {
		files[file.Path] = file
	}
	for name, id := range uiEntries(checked.manifest) {
		js, ok := files[name]
		if !ok {
			continue
		}
		css := files["ui/"+id+"/main.css"]
		if js.Size == 0 || js.Size+css.Size > MaxViewBytes {
			return VerifiedViews{}, pluginerr.New("plugin_ui_size_invalid", "插件界面脚本为空或资源总量超过 4 MiB")
		}
		for _, entry := range []fileRecord{js, css} {
			if entry.Size == 0 {
				continue
			}
			// Never follow a replacement symlink outside the verified extraction.
			data, err := readViewAsset(directory, entry)
			if err != nil {
				return VerifiedViews{}, err
			}
			views.Entries[id] = append(views.Entries[id], ViewAsset{Name: filepath.Ext(entry.Path)[1:], SHA256: entry.SHA256, Size: entry.Size, Content: data})
		}
	}
	return views, nil
}

func readViewAsset(directory string, file fileRecord) (string, error) {
	f, err := os.OpenInRoot(directory, filepath.FromSlash(file.Path))
	if err != nil {
		return "", err
	}
	defer f.Close()
	data := make([]byte, file.Size)
	if _, err := f.ReadAt(data, 0); err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	if hex.EncodeToString(hash[:]) != file.SHA256 || !utf8.Valid(data) {
		return "", pluginerr.New(codePackageDigestMismatch, "插件界面资源校验失败")
	}
	return string(data), nil
}
