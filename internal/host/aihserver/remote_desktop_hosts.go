package aihserver

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	rd "github.com/madou1217/ai_home/internal/runtime/remotedesktop"
	"github.com/madou1217/ai_home/internal/transport/http/readview"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountbrowserapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuicontrolplaneapi"
)

// Only explicit discovery and host actions contact peers, never the frequent
// bridge status poll. Route credentials stay within the serving AIH instance.
func (r *remoteDesktopRuntime) desktopHosts(ctx context.Context, profileID string) ([]rd.DesktopHost, error) {
	localID, err := webuiaccountbrowserapi.ReadServerID(ctx, r.home)
	if err != nil {
		return nil, err
	}
	store, err := webuicontrolplaneapi.ListProfiles(ctx, r.home)
	if err != nil {
		return nil, err
	}
	profiles := requirementProfileList(store)
	if profileID != "" {
		// Legacy clients may specify a profile name. Resolve it against this
		// same snapshot, with an exact ID match taking precedence.
		var matched map[string]any
		for _, profile := range profiles {
			if requirementText(profile, "id") == profileID {
				matched = profile
				break
			}
			if matched == nil && strings.EqualFold(requirementText(profile, "name"), profileID) {
				matched = profile
			}
		}
		if matched == nil {
			return nil, errors.New("server_profile_not_found")
		}
		profiles = []map[string]any{matched}
	}
	var routes []rd.ManagementRoute
	for _, profile := range profiles {
		routes = append(routes, rd.ManagementRoute{
			ProfileID:     requirementText(profile, "id"),
			ProfileName:   requirementText(profile, "name"),
			Endpoint:      strings.TrimRight(requirementText(profile, "endpoint"), "/"),
			ManagementKey: requirementText(profile, "managementKey"),
		})
	}
	return rd.DiscoverHosts(ctx, r.home, localID, routes), ctx.Err()
}

func (r *remoteDesktopRuntime) handleHosts(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet {
		writeRDJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	ctx, cancel := readview.WaitBudget(req)
	defer cancel()
	// Display only. Do not retain route credentials, nor reuse these entries
	// to select a connection: resolveRoutes always verifies the peer afresh.
	hosts, err := r.hostList.Get(ctx, time.Second, 10*time.Second, func(probe context.Context) ([]rd.DesktopHost, error) {
		found, err := r.desktopHosts(probe, "")
		for i, h := range found {
			found[i] = rd.DesktopHost{ID: h.ID, Platform: h.Platform, Name: h.Name, Online: h.Online}
		}
		return found, err
	})
	if ctx.Err() != nil {
		readview.Pending(w)
		return
	}
	if err != nil {
		writeRDJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "无法读取已配对的桌面主机"})
		return
	}
	writeRDJSON(w, http.StatusOK, map[string]any{"hosts": hosts})
}

// ProfileID remains an explicit, pinned route for older clients. Never use a
// different profile as a fallback when the caller specified one.
type desktopTarget struct {
	HostID    string `json:"hostId"`
	ProfileID string `json:"profileId"`
}

func (t desktopTarget) empty() bool { return t.HostID == "" && t.ProfileID == "" }

func (r *remoteDesktopRuntime) resolveRoutes(ctx context.Context, target desktopTarget) ([]rd.ManagementRoute, error) {
	id := strings.TrimSpace(target.ProfileID)
	if (target.HostID == "" && id == "") || (target.HostID != "" && id != "") {
		return nil, errors.New("请指定唯一的远端主机")
	}
	hosts, err := r.desktopHosts(ctx, id)
	if err != nil {
		return nil, err
	}
	return rd.RoutesForHost(hosts, target.HostID)
}

func (r *remoteDesktopRuntime) connectTarget(ctx context.Context, target desktopTarget, expectedID string) (rd.BridgeStatus, error) {
	return r.bridge.Connect(ctx, rd.ConnectRequest{
		HostID:        expectedID,
		ResolveRoutes: func(ctx context.Context) ([]rd.ManagementRoute, error) { return r.resolveRoutes(ctx, target) },
	})
}

func (r *remoteDesktopRuntime) activeTarget(target desktopTarget) desktopTarget {
	if !target.empty() {
		return target
	}
	bridge := r.bridge.Status()
	if bridge.HostID != "" {
		return desktopTarget{HostID: bridge.HostID}
	}
	return desktopTarget{ProfileID: bridge.ProfileID}
}
