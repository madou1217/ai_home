package plugintrust

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	// StoreSchemaVersion 是信任根文件的格式版本，与 Node 的 SIGNATURE_SCHEMA_VERSION 一致。
	StoreSchemaVersion = 1
	// StoreFileName 是信任根文件名，必须与 Node 的 TRUST_STORE_FILE 逐字一致：
	// Node 的 install 校验直接读这个文件，改名等于让已签名插件全部失效。
	StoreFileName = "trusted-keys.json"
	// Algorithm 是唯一支持的发布者签名算法。
	Algorithm = "ed25519"
)

// 错误码与 Node 插件错误码逐字一致：WebUI 与 CLI 都按这些字符串分支。
const (
	CodeSignatureKeyInvalid   = "plugin_signature_key_invalid"
	CodeSignatureKeyIDInvalid = "plugin_signature_key_id_invalid"
	CodeSignatureKeyExpired   = "plugin_signature_key_expired"
	CodeSignatureKeyRevoked   = "plugin_signature_key_revoked"
	CodeTrustStoreInvalid     = "plugin_trust_store_invalid"
)

// keyIDPattern 与 Node 的 KEY_ID_PATTERN 逐字一致。
var keyIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)

// Error 是带错误码的信任根错误；Code 直接作为 /v0/plugins 的 error 字段返回，
// Message 与 Node 的 PluginError.message 对齐（空时由 handler 回落到 Code）。
type Error struct {
	Code    string
	Message string
}

func (err *Error) Error() string {
	if err == nil {
		return ""
	}
	return err.Message
}

func keyError(code string, message string) *Error {
	return &Error{Code: code, Message: message}
}

// TrustStore 读写 <aiHomeDir>/plugins/trusted-keys.json。
//
// 刻意不做进程内缓存：Node 的 install 校验与 CLI 的 trust/untrust 都直接读同一个文件，
// 缓存会让「CLI 刚加入的公钥」在 Go 这边看不见，签名校验就会误判为 untrusted。
type TrustStore struct {
	aiHomeDir string
	now       func() time.Time
}

// NewTrustStore 创建信任根存储。
//
// aiHomeDir 为空时拒绝创建：Node 的空目录会按进程 CWD 拼出相对路径，
// 那会把信任根写到启动目录里，必须由装配方给出真实数据根。
func NewTrustStore(aiHomeDir string) (*TrustStore, error) {
	root := strings.TrimSpace(aiHomeDir)
	if root == "" {
		return nil, errors.New("信任根存储缺少 aiHomeDir")
	}
	return &TrustStore{aiHomeDir: root, now: time.Now}, nil
}

// File 返回信任根文件路径，与 Node trustStorePath 的拼法一致。
func (store *TrustStore) File() string {
	return filepath.Join(store.aiHomeDir, "plugins", StoreFileName)
}

// NormalizePublicKey 校验并归一 Ed25519 公钥 PEM。
//
// Node 用 crypto.createPublicKey + export({type:'spki'}) 做归一：同一把密钥即使
// 文本格式不同（多余空行、CRLF）也会得到同一串 PEM，keyId 与 fingerprint 才稳定。
func NormalizePublicKey(value string) (string, error) {
	input := strings.TrimSpace(value)
	if input == "" {
		return "", keyError(CodeSignatureKeyInvalid, "公钥不能为空")
	}
	block, _ := pem.Decode([]byte(input))
	if block == nil {
		return "", keyError(CodeSignatureKeyInvalid, "公钥不是合法的 Ed25519 PEM")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		// RSA PKCS#1 能被 Node 的 createPublicKey 识别，所以它属于「不是 Ed25519」，
		// 而不是「不是合法 PEM」；错误文案要与 Node 对齐。
		if _, rsaErr := x509.ParsePKCS1PublicKey(block.Bytes); rsaErr == nil {
			return "", keyError(CodeSignatureKeyInvalid, "只支持 Ed25519 公钥")
		}
		return "", keyError(CodeSignatureKeyInvalid, "公钥不是合法的 Ed25519 PEM")
	}
	publicKey, ok := parsed.(ed25519.PublicKey)
	if !ok {
		return "", keyError(CodeSignatureKeyInvalid, "只支持 Ed25519 公钥")
	}
	der, err := x509.MarshalPKIXPublicKey(publicKey)
	if err != nil {
		return "", keyError(CodeSignatureKeyInvalid, "公钥不是合法的 Ed25519 PEM")
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), nil
}

// Fingerprint 是 Node publicKeyId 的同构实现：sha256(归一后的 PEM) 前 24 位 hex。
//
// 注意是对 PEM 文本求哈希，不是对 DER 或原始公钥字节求哈希；换算法会让本机所有
// 已登记的 keyId 失效。
func Fingerprint(publicKeyPEM string) string {
	digest := sha256.Sum256([]byte(publicKeyPEM))
	return hex.EncodeToString(digest[:])[:24]
}

// Grant identifies one active trust grant. Removing or replacing a key creates
// a new grant, so previously opened UI sessions and tickets can never revive.
func Grant(record KeyRecord) string {
	if !record.Active || record.Fingerprint == "" {
		return ""
	}
	return record.AddedAt + "\x00" + record.ExpiresAt + "\x00" + record.Fingerprint
}

// KeyRecord exposes full lifecycle metadata for a key entry in trusted-keys.json.
type KeyRecord struct {
	KeyID        string `json:"keyId"`
	PublicKeyPEM string `json:"-"`
	Fingerprint  string `json:"fingerprint"`
	AddedAt      string `json:"addedAt,omitempty"`
	ExpiresAt    string `json:"expiresAt,omitempty"`
	RevokedAt    string `json:"revokedAt,omitempty"`
	Active       bool   `json:"active"`
	Expired      bool   `json:"expired,omitempty"`
	Revoked      bool   `json:"revoked,omitempty"`
}

func parseLifecycleTime(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	if ts, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return ts, true
	}
	if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return ts, true
	}
	return time.Time{}, false
}

func evaluateKeyLifecycle(now time.Time, expiresAt, revokedAt string) (expired bool, revoked bool) {
	if strings.TrimSpace(revokedAt) != "" {
		ts, ok := parseLifecycleTime(revokedAt)
		// Fail closed: an unparseable or past/current revokedAt marks the key revoked.
		if !ok || !ts.After(now) {
			revoked = true
		}
	}
	if strings.TrimSpace(expiresAt) != "" {
		ts, ok := parseLifecycleTime(expiresAt)
		// Fail closed: an unparseable or past/current expiresAt marks the key expired.
		if !ok || !ts.After(now) {
			expired = true
		}
	}
	return expired, revoked
}

// ReadRecords returns all structurally valid keys in trusted-keys.json along
// with their active/expired/revoked lifecycle state.
func (store *TrustStore) ReadRecords() (map[string]KeyRecord, error) {
	file := store.File()
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]KeyRecord{}, nil
	}
	if err != nil {
		return nil, keyError(CodeTrustStoreInvalid, fmt.Sprintf("信任根文件不可读：%s", file))
	}
	if !json.Valid(data) {
		return nil, keyError(CodeTrustStoreInvalid, fmt.Sprintf("信任根文件不是合法 JSON：%s", file))
	}
	var document struct {
		Keys json.RawMessage `json:"keys"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		return map[string]KeyRecord{}, nil
	}
	if len(document.Keys) == 0 {
		return map[string]KeyRecord{}, nil
	}
	var rawRecords map[string]json.RawMessage
	if err := json.Unmarshal(document.Keys, &rawRecords); err != nil {
		return map[string]KeyRecord{}, nil
	}
	now := store.now().UTC()
	out := make(map[string]KeyRecord, len(rawRecords))
	for keyID, raw := range rawRecords {
		if !keyIDPattern.MatchString(keyID) {
			continue
		}
		var record trustRecord
		if err := json.Unmarshal(raw, &record); err != nil {
			continue
		}
		normalized, normalizeErr := NormalizePublicKey(record.PublicKeyPEM)
		if normalizeErr != nil {
			continue
		}
		expired, revoked := evaluateKeyLifecycle(now, record.ExpiresAt, record.RevokedAt)
		out[keyID] = KeyRecord{
			KeyID:        keyID,
			PublicKeyPEM: normalized,
			Fingerprint:  Fingerprint(normalized),
			AddedAt:      strings.TrimSpace(record.AddedAt),
			ExpiresAt:    strings.TrimSpace(record.ExpiresAt),
			RevokedAt:    strings.TrimSpace(record.RevokedAt),
			Active:       !expired && !revoked,
			Expired:      expired,
			Revoked:      revoked,
		}
	}
	return out, nil
}

// Read 返回 keyId → 归一后的 PEM（仅返回未过期且未撤销的活跃公钥）。
//
// 与 Node readTrustedKeys 一致：文件不存在是空信任根；JSON 语法错误是领域错误；
// 单条记录坏（keyId 不合法、缺 publicKeyPem、PEM 不是 Ed25519）跳过而不是整份失败——
// 否则一把手工写坏的公钥会让所有已签名插件都装不上。
func (store *TrustStore) Read() (map[string]string, error) {
	records, err := store.ReadRecords()
	if err != nil {
		return nil, err
	}
	keys := make(map[string]string, len(records))
	for keyID, record := range records {
		if !record.Active {
			continue
		}
		keys[keyID] = record.PublicKeyPEM
	}
	return keys, nil
}

// trustRecord 是文件里单条公钥记录，字段名与 Node 逐字一致；expiresAt/revokedAt 为可选生命周期字段。
type trustRecord struct {
	PublicKeyPEM string `json:"publicKeyPem"`
	AddedAt      string `json:"addedAt"`
	ExpiresAt    string `json:"expiresAt,omitempty"`
	RevokedAt    string `json:"revokedAt,omitempty"`
}

// trustDocument 是整份信任根文件；Keys 用 map 编码，encoding/json 会按键排序。
type trustDocument struct {
	SchemaVersion int                    `json:"schemaVersion"`
	Keys          map[string]trustRecord `json:"keys"`
}

// Write 原子替换信任根文件：同目录临时文件 + rename，目录 0700、文件 0600。
//
// 为什么每次都重写 addedAt：与 Node writeTrustedKeys 一致——它按当前时间重建所有记录。
// 若这里只给新 key 写 addedAt，同一个文件在两条写路径下就会产出两种形状。
func (store *TrustStore) Write(keys map[string]string) (string, error) {
	addedAt := store.now().UTC().Format("2006-01-02T15:04:05.000Z")
	existing, _ := store.ReadRecords()
	records := make(map[string]trustRecord, len(keys))
	for keyID, publicKeyPEM := range keys {
		rec := trustRecord{PublicKeyPEM: publicKeyPEM, AddedAt: addedAt}
		if prev, ok := existing[keyID]; ok && prev.PublicKeyPEM == publicKeyPEM {
			if prev.AddedAt != "" {
				rec.AddedAt = prev.AddedAt
			}
			rec.ExpiresAt = prev.ExpiresAt
			rec.RevokedAt = prev.RevokedAt
		}
		records[keyID] = rec
	}
	return store.writeRecords(records)
}

func (store *TrustStore) writeRecords(records map[string]trustRecord) (string, error) {
	file := store.File()
	directory := filepath.Dir(file)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return file, keyError(CodeTrustStoreInvalid, fmt.Sprintf("信任根目录不可写：%s", directory))
	}
	document := trustDocument{
		SchemaVersion: StoreSchemaVersion,
		Keys:          records,
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	// Node 的 JSON.stringify 不转义 <>&；PEM 里没有这些字符，但格式要能逐字节对拍。
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(document); err != nil {
		return file, keyError(CodeTrustStoreInvalid, "信任根文件编码失败")
	}
	temp := fmt.Sprintf("%s.%d.%s.tmp", file, os.Getpid(), randomSuffix())
	if err := os.WriteFile(temp, buffer.Bytes(), 0o600); err != nil {
		return file, keyError(CodeTrustStoreInvalid, fmt.Sprintf("信任根文件不可写：%s", file))
	}
	if err := os.Rename(temp, file); err != nil {
		_ = os.Remove(temp)
		return file, keyError(CodeTrustStoreInvalid, fmt.Sprintf("信任根文件不可写：%s", file))
	}
	return file, nil
}

// randomSuffix 生成临时文件名后缀，与 Node 的 crypto.randomBytes(4) 同义。
func randomSuffix() string {
	var buffer [4]byte
	if _, err := rand.Read(buffer[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buffer[:])
}

// AddInput 是一次 trust 请求的输入；与 Node 一样 publicKey 为空时才回落到 publicKeyPem。
type AddInput struct {
	PublicKey      string
	KeyID          string
	ExpiresAt      string
	ReplaceRevoked bool
}

// AddResult 与 Node addTrustedKey 的返回字段逐字对应。
type AddResult struct {
	KeyID       string
	Fingerprint string
	File        string
}

// Add 把一把公钥写入信任根；重复登记同一把公钥是幂等的（覆盖同一条记录）。
func (store *TrustStore) Add(input AddInput) (AddResult, error) {
	publicKeyPEM, err := NormalizePublicKey(input.PublicKey)
	if err != nil {
		return AddResult{}, err
	}
	keyID := strings.TrimSpace(input.KeyID)
	if keyID == "" {
		keyID = Fingerprint(publicKeyPEM)
	}
	if !keyIDPattern.MatchString(keyID) {
		return AddResult{}, keyError(CodeSignatureKeyIDInvalid, "keyId 只允许字母、数字、._:-")
	}
	expiresAt := strings.TrimSpace(input.ExpiresAt)
	if expiresAt != "" {
		ts, ok := parseLifecycleTime(expiresAt)
		if !ok {
			return AddResult{}, keyError(CodeSignatureKeyInvalid, "expiresAt 必须是合法的 RFC3339 时间")
		}
		if !ts.After(store.now().UTC()) {
			return AddResult{}, keyError(CodeSignatureKeyExpired, "expiresAt 必须晚于当前时间")
		}
		expiresAt = ts.UTC().Format("2006-01-02T15:04:05.000Z")
	}
	existing, err := store.ReadRecords()
	if err != nil {
		return AddResult{}, err
	}
	if prev, found := existing[keyID]; found && prev.Revoked && !input.ReplaceRevoked {
		return AddResult{}, keyError(CodeSignatureKeyRevoked,
			fmt.Sprintf("keyId %s 已被吊销，拒绝静默重新启用", keyID))
	}
	addedAt := store.now().UTC().Format("2006-01-02T15:04:05.000Z")
	records := make(map[string]trustRecord, len(existing)+1)
	for id, rec := range existing {
		preserved := rec.AddedAt
		if preserved == "" {
			preserved = addedAt
		}
		records[id] = trustRecord{
			PublicKeyPEM: rec.PublicKeyPEM,
			AddedAt:      preserved,
			ExpiresAt:    rec.ExpiresAt,
			RevokedAt:    rec.RevokedAt,
		}
	}
	targetAddedAt := addedAt
	if prev, found := existing[keyID]; found && prev.PublicKeyPEM == publicKeyPEM && !prev.Revoked {
		if prev.AddedAt != "" {
			targetAddedAt = prev.AddedAt
		}
		if prev.ExpiresAt != "" && expiresAt == "" {
			expiresAt = prev.ExpiresAt
		}
	}
	records[keyID] = trustRecord{
		PublicKeyPEM: publicKeyPEM,
		AddedAt:      targetAddedAt,
		ExpiresAt:    expiresAt,
	}
	file, err := store.writeRecords(records)
	if err != nil {
		return AddResult{}, err
	}
	return AddResult{KeyID: keyID, Fingerprint: Fingerprint(publicKeyPEM), File: file}, nil
}

// RevokeResult reports the outcome of revoking a trusted publisher key.
type RevokeResult struct {
	KeyID     string
	Revoked   bool
	RevokedAt string
	File      string
}

// Revoke marks an existing trusted key as revoked with a UTC timestamp while
// preserving the record so signature verification explicitly rejects it.
func (store *TrustStore) Revoke(keyID string) (RevokeResult, error) {
	id := strings.TrimSpace(keyID)
	if id == "" {
		return RevokeResult{}, keyError(CodeSignatureKeyIDInvalid, CodeSignatureKeyIDInvalid)
	}
	existing, err := store.ReadRecords()
	if err != nil {
		return RevokeResult{}, err
	}
	target, found := existing[id]
	if !found {
		return RevokeResult{KeyID: id, Revoked: false, File: store.File()}, nil
	}
	nowStr := store.now().UTC().Format("2006-01-02T15:04:05.000Z")
	records := make(map[string]trustRecord, len(existing))
	for k, rec := range existing {
		added := rec.AddedAt
		if added == "" {
			added = nowStr
		}
		records[k] = trustRecord{
			PublicKeyPEM: rec.PublicKeyPEM,
			AddedAt:      added,
			ExpiresAt:    rec.ExpiresAt,
			RevokedAt:    rec.RevokedAt,
		}
	}
	revokedAt := target.RevokedAt
	if revokedAt == "" {
		revokedAt = nowStr
		rec := records[id]
		rec.RevokedAt = revokedAt
		records[id] = rec
		if _, err := store.writeRecords(records); err != nil {
			return RevokeResult{}, err
		}
	}
	return RevokeResult{KeyID: id, Revoked: true, RevokedAt: revokedAt, File: store.File()}, nil
}

// RemoveResult 与 Node removeTrustedKey 的返回字段逐字对应。
type RemoveResult struct {
	KeyID   string
	Removed bool
	File    string
}

// Remove 按 keyId 撤销公钥；不存在的 keyId 是幂等 no-op（removed=false，不重写文件）。
//
// 与 Node 一致：这里只要求 keyId 非空，不校验字符集——不存在的字符串删不掉任何东西，
// 提前报「格式非法」只会让调用方多一条无意义的错误分支。
func (store *TrustStore) Remove(keyID string) (RemoveResult, error) {
	id := strings.TrimSpace(keyID)
	if id == "" {
		// Node 的 PluginError 默认 message 等于 code，这里显式写成同一个字符串。
		return RemoveResult{}, keyError(CodeSignatureKeyIDInvalid, CodeSignatureKeyIDInvalid)
	}
	existing, err := store.ReadRecords()
	if err != nil {
		return RemoveResult{}, err
	}
	_, removed := existing[id]
	if removed {
		nowStr := store.now().UTC().Format("2006-01-02T15:04:05.000Z")
		records := make(map[string]trustRecord, len(existing)-1)
		for k, rec := range existing {
			if k == id {
				continue
			}
			preserved := rec.AddedAt
			if preserved == "" {
				preserved = nowStr
			}
			records[k] = trustRecord{
				PublicKeyPEM: rec.PublicKeyPEM,
				AddedAt:      preserved,
				ExpiresAt:    rec.ExpiresAt,
				RevokedAt:    rec.RevokedAt,
			}
		}
		if _, err := store.writeRecords(records); err != nil {
			return RemoveResult{}, err
		}
	}
	return RemoveResult{KeyID: id, Removed: removed, File: store.File()}, nil
}

// TrustedKey 是 GET /trusted 的列表项，字段与 Node listTrustedKeys 一致。
type TrustedKey struct {
	KeyID       string `json:"keyId"`
	Fingerprint string `json:"fingerprint"`
	Algorithm   string `json:"algorithm"`
	ExpiresAt   string `json:"expiresAt,omitempty"`
	RevokedAt   string `json:"revokedAt,omitempty"`
}

// List 返回全部活跃的可信公钥。
func (store *TrustStore) List() ([]TrustedKey, error) {
	records, err := store.ReadRecords()
	if err != nil {
		return nil, err
	}
	identifiers := make([]string, 0, len(records))
	for keyID, rec := range records {
		if !rec.Active {
			continue
		}
		identifiers = append(identifiers, keyID)
	}
	sort.Strings(identifiers)
	list := make([]TrustedKey, 0, len(identifiers))
	for _, keyID := range identifiers {
		rec := records[keyID]
		list = append(list, TrustedKey{
			KeyID:       keyID,
			Fingerprint: rec.Fingerprint,
			Algorithm:   Algorithm,
			ExpiresAt:   rec.ExpiresAt,
			RevokedAt:   rec.RevokedAt,
		})
	}
	return list, nil
}
