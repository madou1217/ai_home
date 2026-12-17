// Package launchprofile remembers the last launch configuration for one
// logical target (provider + surface + account + instance slot).
//
// Profiles deliberately store a ProxySpec (selector or URL) instead of only a
// resolved entry: a remembered region must be re-resolved on the next launch,
// and a temporary port must not be reused after the server restarts. No
// credential is stored here.
package launchprofile

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/configsnapshot"
	"github.com/madou1217/ai_home/internal/runtime/netguard"
)

// ErrChanged means another client modified the selected app's profile.
var ErrChanged = errors.New("启动配置已变更，请重新读取后再操作")

// Profile is the durable launch configuration for one target.
type Profile struct {
	Target      netguard.Target `json:"target"`
	Policy      netguard.Policy `json:"policy"`
	LastProxy   string          `json:"lastProxy,omitempty"`
	LastExitIP  string          `json:"lastExitIP,omitempty"`
	LastRegion  string          `json:"lastRegion,omitempty"`
	LastSuccess int64           `json:"lastSuccess,omitempty"`
	UpdatedAt   int64           `json:"updatedAt,omitempty"`
}

// Store persists profiles under <aiHome>/run/launch-profiles.json.
type Store struct {
	path string
}

// New creates a store rooted at the AIH home directory.
func New(aiHomeDir string) *Store {
	return &Store{
		path: filepath.Join(aiHomeDir, "run", "launch-profiles.json"),
	}
}

func key(target netguard.Target) string {
	return strings.Join([]string{
		strings.TrimSpace(target.Provider),
		strings.TrimSpace(target.Surface),
		strings.TrimSpace(target.AccountRef),
		strings.TrimSpace(target.InstanceSlot),
	}, "\x1f")
}

// NormalizeTarget trims the target fields and rejects an empty provider.
func NormalizeTarget(target netguard.Target) (netguard.Target, error) {
	target.Provider = strings.TrimSpace(target.Provider)
	target.Surface = strings.TrimSpace(target.Surface)
	target.AccountRef = strings.TrimSpace(target.AccountRef)
	target.InstanceSlot = strings.TrimSpace(target.InstanceSlot)
	if strings.ContainsAny(target.Provider+target.Surface+target.AccountRef+target.InstanceSlot, "\x00\x1f\r\n") {
		return netguard.Target{}, errors.New("启动配置标识包含非法字符")
	}
	if target.Provider == "" {
		return netguard.Target{}, errors.New("launch profile 需要 provider")
	}
	if target.Surface == "" {
		target.Surface = "desktop"
	}
	return target, nil
}

// CLI processes and the running server share this file. Never cache its
// contents across operations or publish a map read before taking the lock.
func decode(snapshot configsnapshot.Snapshot) (map[string]Profile, error) {
	var profiles map[string]Profile
	if len(snapshot.Content) != 0 {
		if err := json.Unmarshal(snapshot.Content, &profiles); err != nil {
			return nil, fmt.Errorf("解析 %s 失败: %w", snapshot.Path, err)
		}
	}
	if profiles == nil {
		profiles = make(map[string]Profile)
	}
	return profiles, nil
}

func (store *Store) read() (map[string]Profile, error) {
	snapshot, err := configsnapshot.Read(store.path)
	if err != nil {
		return nil, err
	}
	return decode(snapshot)
}

func (store *Store) update(target netguard.Target, expected *int64, change func(map[string]Profile)) error {
	_, err := configsnapshot.Update(store.path, func(snapshot configsnapshot.Snapshot) ([]byte, bool, error) {
		profiles, err := decode(snapshot)
		if err != nil {
			return nil, false, err
		}
		if expected != nil && profiles[key(target)].UpdatedAt != *expected {
			return nil, false, ErrChanged
		}
		change(profiles)
		data, err := json.MarshalIndent(profiles, "", "  ")
		return data, false, err
	})
	return err
}

// InvalidProfileError exposes only the version needed for a guarded reset.
// Never send a rejected URL, credentials or launch parameters back to the UI.
type InvalidProfileError struct{ Version int64 }

func (*InvalidProfileError) Error() string {
	return "原启动配置无效，请重置后重新选择网络设置"
}

// Get returns the profile for a target.
func (store *Store) Get(target netguard.Target) (Profile, bool, error) {
	target, err := NormalizeTarget(target)
	if err != nil {
		return Profile{}, false, err
	}
	profiles, err := store.read()
	if err != nil {
		return Profile{}, false, err
	}
	profile, ok := profiles[key(target)]
	if err := safeProxy(profile.Policy.Proxy, profile.LastProxy); err != nil {
		return Profile{}, false, &InvalidProfileError{Version: profile.UpdatedAt}
	}
	return profile, ok, nil
}

// Remember records only confirmed launches. The version from resolution
// protects edits made while network preflight or application startup ran.
func (store *Store) Remember(target netguard.Target, policy netguard.Policy, lastProxy, lastRegion string, version int64) (Profile, error) {
	return store.Put(Profile{Target: target, Policy: policy, LastProxy: strings.TrimSpace(lastProxy), LastRegion: strings.TrimSpace(lastRegion), LastSuccess: time.Now().UnixMilli(), UpdatedAt: version})
}

// Put checks the version under the cross-process lock. Zero means the caller
// observed no profile. Two edits in the same millisecond still get distinct versions.
func (store *Store) Put(profile Profile) (Profile, error) {
	target, err := NormalizeTarget(profile.Target)
	if err != nil {
		return Profile{}, err
	}
	profile.Target = target
	if err := ValidateDesktopPolicy(profile.Policy); err != nil {
		return Profile{}, err
	}
	if err := safeProxy(profile.Policy.Proxy, profile.LastProxy); err != nil {
		return Profile{}, err
	}
	version := profile.UpdatedAt
	err = store.update(target, &version, func(profiles map[string]Profile) {
		profile.UpdatedAt = max(time.Now().UnixMilli(), version+1)
		profiles[key(target)] = profile
	})
	if err != nil {
		return Profile{}, err
	}
	return profile, nil
}

// Delete removes one profile. CLI resets deliberately target its current value.
func (store *Store) Delete(target netguard.Target, expected *int64) error {
	target, err := NormalizeTarget(target)
	if err != nil {
		return err
	}
	return store.update(target, expected, func(profiles map[string]Profile) { delete(profiles, key(target)) })
}

// List returns all profiles ordered by most recent update first.
func (store *Store) List() ([]Profile, error) {
	rows, err := store.read()
	if err != nil {
		return nil, err
	}
	profiles := make([]Profile, 0, len(rows))
	for _, profile := range rows {
		if err := safeProxy(profile.Policy.Proxy, profile.LastProxy); err != nil {
			return nil, err
		}
		profiles = append(profiles, profile)
	}
	sort.Slice(profiles, func(i, j int) bool {
		return profiles[i].UpdatedAt > profiles[j].UpdatedAt
	})
	return profiles, nil
}
