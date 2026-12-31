package main

import (
	"encoding/base64"
	"fmt"
	"sort"
	"strings"

	"github.com/madou1217/ai_home/core/network"
)

func renderNetworkIdentityHUD(runtime commandRuntime, node network.NodeID, publicKey string) bool {
	return renderOperationHUD(runtime, "节点身份", "本机", []cliKV{{"Node ID", string(node)}, {"Public key", publicKey}}, []string{"节点身份不代表已配对或链路可达；--json 输出完整结构。"})
}

func renderNetworkPeersHUD(runtime commandRuntime, node network.NodeID, peers []network.TrustRecord) bool {
	h, ok := newCLIHUD(runtime, "网络节点", fmt.Sprintf("%d peers", len(peers)))
	if !ok {
		return false
	}
	h.Section("本机", "")
	h.ReportFields([]cliKV{{"Node ID", string(node)}})
	if len(peers) == 0 {
		h.Empty("没有已登记的对端节点")
	}
	for _, peer := range peers {
		h.Section("对端", string(peer.State))
		services := make([]string, 0, len(peer.AllowedServices))
		for service, allowed := range peer.AllowedServices {
			if allowed {
				services = append(services, string(service))
			}
		}
		sort.Strings(services)
		h.ReportFields([]cliKV{{"Node ID", string(peer.Node)}, {"Public key", base64.StdEncoding.EncodeToString(peer.Key)}, {"状态", string(peer.State)}, {"Epoch", fmt.Sprint(peer.Epoch)}, {"允许服务", strings.Join(services, ", ")}})
	}
	h.WriteTo(runtime.stdout)
	return true
}

func renderNetworkPathsHUD(runtime commandRuntime, node network.NodeID, paths []network.Candidate) bool {
	h, ok := newCLIHUD(runtime, "网络路径", fmt.Sprintf("%d paths", len(paths)))
	if !ok {
		return false
	}
	h.Section("本机", "")
	h.ReportFields([]cliKV{{"Node ID", string(node)}})
	h.ReportText("以下为登记的候选路径，不是连通性证明。")
	if len(paths) == 0 {
		h.Empty("没有已登记的候选路径")
	}
	for _, path := range paths {
		h.Section(string(path.ID), string(path.Mode))
		h.ReportFields([]cliKV{{"Path ID", string(path.ID)}, {"Source", string(path.Source)}, {"Target", string(path.Target)}, {"Service", string(path.Service)}, {"Transport", path.Transport}, {"Endpoint", path.Endpoint}, {"Mode", string(path.Mode)}})
	}
	h.WriteTo(runtime.stdout)
	return true
}
