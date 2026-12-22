package egress

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

type readDocument func(key string, target any) bool

func upstreamReader(ctx context.Context, home string) readDocument {
	return func(key string, target any) bool {
		found, err := readJSONKV(ctx, home, key, target)
		return err == nil && found
	}
}

// Only database documents are shared by host. Presets depend on the provider;
// a corrupt account fact must not deny another account using the same host.
type upstreamBucket struct {
	policy   UpstreamPolicy
	evidence map[string]UpstreamEvidenceEntry
	scoped   []UpstreamEvidenceEntry
	failure  string
}

type upstreamSnapshot struct {
	hosts   map[string]*upstreamBucket
	invalid map[evidenceOwner]bool
	ttlMS   int64
	failure string
}

const (
	decisionReadFailed = "egress_pool_upstream_read_failed"
	policyReadFailed   = "egress_pool_upstream_policy_read_failed"
	evidenceReadFailed = "egress_pool_evidence_read_failed"
	invalidEvidence    = "egress_pool_evidence_invalid"
)

// Missing keys are defaults. A present value must be a decodable JSON object;
// in particular unmarshalling JSON null into a struct would otherwise succeed.
func readDecisionObject(ctx context.Context, tx *sql.Tx, key string, dst any, failure, invalid string) string {
	raw, found, err := appstate.ReadRawKVStrict(ctx, tx, key)
	if err != nil {
		return failure
	}
	if !found {
		return ""
	}
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") || json.Unmarshal([]byte(raw), dst) != nil {
		return invalid
	}
	return ""
}

func (b *upstreamBucket) read(ctx context.Context, tx *sql.Tx, host string) string {
	const invalidPolicy = "egress_pool_upstream_policy_invalid"
	var policy UpstreamPolicy
	if reason := readDecisionObject(ctx, tx, upstreamPolicyKeyPrefix+host, &policy, policyReadFailed, invalidPolicy); reason != "" {
		return reason
	}
	b.policy = NormalizeUpstreamPolicy(policy)
	if len(b.policy.Rules) != len(policy.Rules) {
		return invalidPolicy // Never silently discard a persisted restriction.
	}
	if reason := readDecisionObject(ctx, tx, upstreamEvidenceKeyPrefix+host, &b.evidence, evidenceReadFailed, invalidEvidence); reason != "" {
		return reason
	}
	for key, entry := range b.evidence {
		norm, ok := normalizeUpstreamEvidenceEntry(entry)
		if !ok || strings.TrimSpace(key) == "" || (norm.Scope != ScopeLegacy && (norm.UpstreamID != host || norm.At <= 0)) {
			return invalidEvidence
		}
		b.evidence[key] = norm
	}
	return ""
}

// One read-only transaction per plan or matrix. Scan the scoped prefix once,
// and read policy/history only for requested hosts. Never cache across plans.
func loadUpstreamSnapshot(ctx context.Context, home string, targets []*UpstreamInfo, cfg *ServerConfigEgress) *upstreamSnapshot {
	s := &upstreamSnapshot{hosts: make(map[string]*upstreamBucket)}
	for _, u := range targets {
		if u != nil {
			id := NormalizeUpstreamID(u.ID)
			if s.hosts[id] == nil {
				s.hosts[id] = &upstreamBucket{}
			}
		}
	}
	if cfg != nil {
		s.ttlMS = cfg.EgressEvidenceTTLMS
	}
	if len(s.hosts) > 0 {
		s.failure = s.read(ctx, home, cfg == nil)
	}
	return s
}

func (s *upstreamSnapshot) read(ctx context.Context, home string, readTTL bool) string {
	path, err := appStateDBPath(home)
	if err != nil {
		return decisionReadFailed
	}
	// SQLite reports a missing file as a generic open error. Only an actual
	// absence is equivalent to a fresh install, not a failed stat or open.
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return ""
	} else if err != nil {
		return decisionReadFailed
	}
	db, err := appstate.OpenReadOnly(ctx, path)
	if err != nil {
		return decisionReadFailed
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return decisionReadFailed
	}
	defer tx.Rollback()
	if readTTL {
		var cfg struct {
			TTL int64 `json:"egressEvidenceTtlMs"`
		}
		if reason := readDecisionObject(ctx, tx, serverConfigKey, &cfg, "egress_pool_server_config_read_failed", "egress_pool_server_config_invalid"); reason != "" {
			return reason
		}
		s.ttlMS = NormalizeUpstreamPolicy(UpstreamPolicy{EvidenceTTLMS: cfg.TTL}).EvidenceTTLMS
	}
	kv, err := appstate.ReadRawKVPrefixStrict(ctx, tx, scopedEvidencePrefix)
	if err != nil {
		return evidenceReadFailed
	}
	if !s.indexScopedEvidence(kv) {
		return invalidEvidence
	}
	for host, bucket := range s.hosts {
		bucket.failure = bucket.read(ctx, tx, host)
	}
	return ""
}

func (s *upstreamSnapshot) problem(u *UpstreamInfo, ref string) string {
	if s.failure != "" {
		return s.failure
	}
	host := NormalizeUpstreamID(u.ID)
	if reason := s.hosts[host].failure; reason != "" {
		return reason
	}
	if len(s.invalid) != 0 {
		for _, provider := range []string{"", u.Provider} {
			if s.invalid[evidenceOwner{host: host, provider: provider}] ||
				s.invalid[evidenceOwner{host: host, provider: provider, account: ref}] {
				return invalidEvidence
			}
		}
	}
	return ""
}

func (s *upstreamSnapshot) decision(u *UpstreamInfo) *UpstreamDecisionContext {
	bucket := s.hosts[NormalizeUpstreamID(u.ID)]
	policy := bucket.policy
	// resolveDecisionNodeRefs mutates the rule slice and the history map.
	policy.Rules = slices.Clone(policy.Rules)
	ttl := policy.EvidenceTTLMS
	if ttl <= 0 {
		ttl = s.ttlMS
	}
	return &UpstreamDecisionContext{
		Upstream: u, Policy: policy, Hints: UpstreamHints(u), TTLMS: ttl,
		Evidence: maps.Clone(bucket.evidence), ScopedEvidence: bucket.scoped,
	}
}

func (m *Manager) viewDecisions(ctx context.Context, upstreams []*UpstreamInfo, cfg ServerConfigEgress, accountRef string) (map[string]*UpstreamDecisionContext, error) {
	s := loadUpstreamSnapshot(ctx, m.aiHomeDir, upstreams, &cfg)
	out := make(map[string]*UpstreamDecisionContext, len(upstreams))
	for _, u := range upstreams {
		if reason := s.problem(u, accountRef); reason != "" {
			return nil, errors.New(reason)
		}
		out[u.ID] = s.decision(u)
	}
	return out, nil
}
