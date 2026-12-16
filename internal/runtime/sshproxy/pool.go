package sshproxy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/subaggregator"
)

const managedSourceID = "aih-managed-ssh"

// publish updates only our managed source, using the canonical pool store lock.
// Identity is the SSH connection ID, not the ephemeral local listener port.
func (s *Supervisor) publish() error {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	store := subaggregator.NewStore(s.aiHome)
	_, err := store.MutateProxyPool(func(data *subaggregator.ProxyPoolStoreData) error {
		// Refreshing a connection is not authorization to re-enable a source.
		enabled := true
		subs := make([]subaggregator.Subscription, 0, len(data.Subscriptions)+1)
		for _, sub := range data.Subscriptions {
			if sub.ID == managedSourceID {
				enabled = enabled && sub.Enabled
			} else {
				subs = append(subs, sub)
			}
		}
		disabled := make(map[string]bool)
		retained := make([]subaggregator.ProxyNode, 0, len(data.Nodes))
		for _, node := range data.Nodes {
			if node.Str("managedBy") != "sshproxy" {
				retained = append(retained, node)
			} else if node["enabled"] == false {
				disabled[node.Str("id")] = true
			}
		}
		nodes, registry := s.publishedOutlets(enabled, disabled)
		if err := writeRegistry(filepath.Join(s.aiHome, "run", "ssh-proxy-endpoints.json"), registry); err != nil {
			return err
		}
		data.Nodes = append(retained, nodes...)
		if len(nodes) > 0 || !enabled {
			now := time.Now().UnixMilli()
			subs = append(subs, subaggregator.Subscription{ID: managedSourceID, Name: "SSH 受管出口", Kind: "managed", Enabled: enabled, NodeCount: len(nodes), LastSyncedAt: &now})
		}
		data.Subscriptions = subs
		return nil
	})
	return err
}

func (s *Supervisor) publishedOutlets(enabled bool, disabled map[string]bool) ([]subaggregator.ProxyNode, map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	nodes := make([]subaggregator.ProxyNode, 0, len(s.entries))
	registry := map[string]any{}
	for id, entry := range s.entries {
		nodeID, identity := "ssh:"+id, "ssh|"+id
		node := subaggregator.ProxyNode{
			"id": nodeID, "name": entry.spec.Name, "protocol": "http", "server": "127.0.0.1", "port": 0,
			"source": "ssh", "managedBy": "sshproxy", "sshConnectionId": id, "subscriptionId": managedSourceID,
			"available": false, "lifecycle": "connecting", "exitIdentity": identity, "ownerPid": os.Getpid(),
		}
		if !entry.checkedAt.IsZero() {
			node["updatedAt"] = entry.checkedAt.UnixMilli()
		}
		switch {
		case !enabled || disabled[nodeID]:
			node["lifecycle"] = "disabled"
			if disabled[nodeID] {
				node["enabled"] = false
			}
		case entry.ready():
			node["port"], node["username"], node["password"] = entry.port, "aih", entry.token
			node["available"], node["lifecycle"] = true, "ready"
			registry[id] = map[string]any{"port": entry.port, "tokenHash": digest(entry.token), "ownerPid": os.Getpid(), "nodeId": nodeID, "exitIdentity": identity}
		case entry.err != "" || !entry.checkedAt.IsZero():
			node["lifecycle"], node["error"] = "error", entry.unavailableReason()
		}
		nodes = append(nodes, node)
	}
	// Engine tags are positional; a probe refresh must not reorder the pool.
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Str("id") < nodes[j].Str("id") })
	return nodes, registry
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
func writeRegistry(path string, entries map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".ssh-proxy-registry-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	data, err := jsonRegistry(entries)
	if err == nil {
		_, err = f.Write(data)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
func jsonRegistry(entries map[string]any) ([]byte, error) {
	return json.Marshal(map[string]any{"ownerPid": os.Getpid(), "endpoints": entries})
}
func (s *Supervisor) ProxyURL(id string) (string, error) {
	s.mu.Lock()
	entry := s.entries[id]
	if s.closed || !entry.ready() {
		s.mu.Unlock()
		return "", fmt.Errorf("SSH proxy unavailable")
	}
	s.mu.Unlock()
	if err := s.checkSource(context.Background(), id, entry.generation, true); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.entries[id] != entry || !entry.ready() {
		return "", fmt.Errorf("SSH proxy unavailable")
	}
	return fmt.Sprintf("http://aih:%s@127.0.0.1:%d", entry.token, entry.port), nil
}
