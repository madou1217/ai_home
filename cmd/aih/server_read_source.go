package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/accounts/managementapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuicontrolplaneapi"
)

// Public provenance is separate from the private connection. Never serialize a
// connection, profile store or management Config to terminal/JSON output.
type serverReadOrigin struct {
	Kind      string `json:"kind"`
	ProfileID string `json:"profileId"`
	Name      string `json:"name"`
}

type savedServerRead struct {
	origin *serverReadOrigin
	config managementapi.Config
	client *managementapi.Client
}

// All read-only command shortcuts resolve the same exact/unique-substring/active
// selection. Resolution never activates a profile and never falls back locally.
func resolveSavedServerRead(ctx context.Context, runtime commandRuntime, home, requested string) (*savedServerRead, error) {
	store, err := webuicontrolplaneapi.ListProfiles(ctx, home)
	if err != nil {
		return nil, fmt.Errorf("读取已保存 Server 失败: %w", err)
	}
	requested = strings.TrimSpace(requested)
	if strings.EqualFold(requested, "active") {
		requested = ""
	} else if findServerProfile(store, requested) == nil {
		matches := []string{}
		for _, profile := range profileList(store) {
			if strings.Contains(strings.ToLower(textValueFromMap(profile, "name")), strings.ToLower(requested)) {
				matches = append(matches, textValueFromMap(profile, "id"))
			}
		}
		if len(matches) > 1 {
			return nil, errors.New("Server 名称匹配多个连接，请用 aih server ls 查看完整名称或 ID")
		}
		if len(matches) == 1 {
			requested = matches[0]
		}
	}
	profile, id, err := selectRemoteProfile(store, requested)
	if err != nil {
		return nil, err
	}
	config := managementapi.Config{BaseURL: textValueFromMap(profile, "endpoint"), ManagementKey: textValueFromMap(profile, "managementKey")}
	client, err := managementapi.New(runtime.managementAPI, config)
	if err != nil {
		return nil, errors.New("所选 Server 缺少有效的管理连接，请检查 aih server ls")
	}
	return &savedServerRead{origin: &serverReadOrigin{Kind: "server", ProfileID: id, Name: lsCleanLine(textValueFromMap(profile, "name"))}, config: config, client: client}, nil
}
