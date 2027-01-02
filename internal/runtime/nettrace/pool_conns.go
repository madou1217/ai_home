package nettrace

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type poolStateLite struct {
	ControllerPort int               `json:"controllerPort"`
	Secret         string            `json:"secret"`
	Lanes          map[string]string `json:"lanes"`
	NodeIDs        map[string]string `json:"nodeIds"`
}

type clashConnectionsResp struct {
	UploadTotal   int64             `json:"uploadTotal"`
	DownloadTotal int64             `json:"downloadTotal"`
	Connections   []clashConnection `json:"connections"`
}

type clashConnection struct {
	ID       string   `json:"id"`
	Upload   int64    `json:"upload"`
	Download int64    `json:"download"`
	Start    string   `json:"start"`
	Chains   []string `json:"chains"`
	Rule     string   `json:"rule"`
	Metadata struct {
		Network         string `json:"network"`
		Type            string `json:"type"`
		Host            string `json:"host"`
		DestinationIP   string `json:"destinationIP"`
		DestinationPort string `json:"destinationPort"`
	} `json:"metadata"`
}

func (s *Service) samplePoolConnections(ctx context.Context) ([]PoolConnectionView, int64, int64, int64, int64) {
	s.poolMu.Lock()
	if !s.poolLastAt.IsZero() && time.Since(s.poolLastAt) < time.Second && s.poolLastView != nil {
		views := append([]PoolConnectionView(nil), s.poolLastView...)
		upBps, downBps, upTot, downTot := s.poolUpBps, s.poolDownBps, s.poolUpTot, s.poolDownTot
		s.poolMu.Unlock()
		return views, upBps, downBps, upTot, downTot
	}
	s.poolMu.Unlock()

	if strings.TrimSpace(s.aiHomeDir) == "" {
		return []PoolConnectionView{}, 0, 0, 0, 0
	}
	raw, err := os.ReadFile(filepath.Join(s.aiHomeDir, "run", "egress-pool", "state.json"))
	if err != nil {
		return []PoolConnectionView{}, 0, 0, 0, 0
	}
	var st poolStateLite
	if json.Unmarshal(raw, &st) != nil || st.ControllerPort <= 0 {
		return []PoolConnectionView{}, 0, 0, 0, 0
	}
	callCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/connections", st.ControllerPort), nil)
	if err != nil {
		return []PoolConnectionView{}, 0, 0, 0, 0
	}
	if st.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+st.Secret)
	}
	client := &http.Client{Timeout: 1500 * time.Millisecond, Transport: &http.Transport{Proxy: nil}}
	resp, err := client.Do(req)
	if err != nil {
		return []PoolConnectionView{}, 0, 0, 0, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return []PoolConnectionView{}, 0, 0, 0, 0
	}
	var body clashConnectionsResp
	if json.NewDecoder(resp.Body).Decode(&body) != nil {
		return []PoolConnectionView{}, 0, 0, 0, 0
	}

	// Build lane -> accountRef and lane -> listen_port lookups from sing-box.json inbounds if available.
	laneToAccount, laneToPort := buildLaneMaps(s.aiHomeDir, st.Lanes)
	enricher := s.currentEnricher()
	now := time.Now()

	s.poolMu.Lock()
	defer s.poolMu.Unlock()
	nextSamples := make(map[string]poolSample, len(body.Connections))
	views := make([]PoolConnectionView, 0, len(body.Connections))
	var totalUpBps, totalDownBps int64

	for _, c := range body.Connections {
		startedMS := now.UnixMilli()
		if t, parseErr := time.Parse(time.RFC3339Nano, c.Start); parseErr == nil {
			startedMS = t.UnixMilli()
		}
		lane := extractLaneTag(c.Metadata.Type, c.Chains)
		laneLower := strings.ToLower(lane)
		accountRef := laneToAccount[laneLower]
		lanePort := laneToPort[laneLower]
		provider := ""
		if accountRef != "" && enricher != nil {
			provider = enricher.EnrichAccount(accountRef)
		}
		nodeTag := ""
		for _, ch := range c.Chains {
			if strings.HasPrefix(ch, "node-") {
				nodeTag = ch
				break
			}
		}
		if nodeTag == "" && len(c.Chains) > 0 {
			nodeTag = c.Chains[0]
		}
		nodeID := st.NodeIDs[nodeTag]
		nodeLabel := nodeTag
		exitIP := ""
		region := ""
		if enricher != nil && nodeTag != "" {
			info := enricher.EnrichNodeTag(nodeTag)
			if info.NodeID != "" {
				nodeID = info.NodeID
			}
			if info.NodeLabel != "" {
				nodeLabel = info.NodeLabel
			}
			exitIP = info.ExitIP
			region = info.Region
		}

		var upBps, downBps int64
		if prev, ok := s.poolPrevMap[c.ID]; ok {
			dtMS := max(int64(1), now.Sub(prev.at).Milliseconds())
			if c.Upload >= prev.upload {
				upBps = bytesPerSecond(c.Upload-prev.upload, dtMS)
			}
			if c.Download >= prev.download {
				downBps = bytesPerSecond(c.Download-prev.download, dtMS)
			}
		} else if ageMS := max(int64(1), now.UnixMilli()-startedMS); ageMS > 0 {
			upBps = bytesPerSecond(c.Upload, ageMS)
			downBps = bytesPerSecond(c.Download, ageMS)
		}
		totalUpBps += upBps
		totalDownBps += downBps
		nextSamples[c.ID] = poolSample{upload: c.Upload, download: c.Download, at: now}

		dest := c.Metadata.DestinationIP
		if c.Metadata.DestinationPort != "" {
			if dest != "" {
				dest += ":" + c.Metadata.DestinationPort
			} else if c.Metadata.Host != "" {
				dest = c.Metadata.Host + ":" + c.Metadata.DestinationPort
			}
		}
		views = append(views, PoolConnectionView{
			ID:          c.ID,
			AccountRef:  accountRef,
			Provider:    provider,
			Lane:        lane,
			LanePort:    lanePort,
			NodeTag:     nodeTag,
			NodeID:      nodeID,
			NodeLabel:   nodeLabel,
			ExitIP:      exitIP,
			Region:      region,
			TargetHost:  c.Metadata.Host,
			Destination: dest,
			Network:     c.Metadata.Network,
			Chains:      c.Chains,
			Rule:        c.Rule,
			StartedAtMS: startedMS,
			Upload:      c.Upload,
			Download:    c.Download,
			UploadBps:   upBps,
			DownloadBps: downBps,
		})
	}
	sort.Slice(views, func(i, j int) bool {
		return views[i].StartedAtMS > views[j].StartedAtMS
	})
	s.poolPrevMap = nextSamples
	s.poolLastAt = now
	s.poolLastView = views
	s.poolUpBps = totalUpBps
	s.poolDownBps = totalDownBps
	s.poolUpTot = body.UploadTotal
	s.poolDownTot = body.DownloadTotal
	return views, totalUpBps, totalDownBps, body.UploadTotal, body.DownloadTotal
}

func extractLaneTag(metaType string, chains []string) string {
	for _, ch := range chains {
		if strings.HasPrefix(strings.ToUpper(ch), "LANE-") {
			return strings.ToUpper(ch)
		}
	}
	if _, after, ok := strings.Cut(metaType, "aih-lane-"); ok {
		return "LANE-" + strings.TrimSpace(after)
	}
	return ""
}

func buildLaneMaps(aiHomeDir string, lanes map[string]string) (map[string]string, map[string]int) {
	laneToAcct := make(map[string]string)
	laneToPort := make(map[string]int)
	portToAcct := make(map[int]string, len(lanes))
	for acct, rawURL := range lanes {
		if idx := strings.LastIndex(rawURL, ":"); idx >= 0 {
			var p int
			fmt.Sscanf(rawURL[idx+1:], "%d", &p)
			if p > 0 {
				portToAcct[p] = acct
			}
		}
	}
	raw, err := os.ReadFile(filepath.Join(aiHomeDir, "run", "egress-pool", "sing-box.json"))
	if err != nil {
		return laneToAcct, laneToPort
	}
	var doc struct {
		Inbounds []struct {
			Tag        string `json:"tag"`
			ListenPort int    `json:"listen_port"`
		} `json:"inbounds"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return laneToAcct, laneToPort
	}
	for _, inb := range doc.Inbounds {
		if strings.HasPrefix(inb.Tag, "aih-lane-") && inb.ListenPort > 0 {
			laneKey := "lane-" + strings.TrimPrefix(inb.Tag, "aih-lane-")
			laneToPort[laneKey] = inb.ListenPort
			if acct, ok := portToAcct[inb.ListenPort]; ok {
				laneToAcct[laneKey] = acct
			}
		}
	}
	return laneToAcct, laneToPort
}
