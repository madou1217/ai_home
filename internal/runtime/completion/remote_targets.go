package completion

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/remoteexecutionapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuicontrolplaneapi"
)

const remoteCompletionTimeout = 2 * time.Second

// listRemoteTargetCandidates is deliberately fail-closed. A remote catalog
// outage yields no choices; it never substitutes local model/account facts.
// The Server returns execution facts only; choices are filtered locally.
func listRemoteTargetCandidates(aiHome string, request remoteTargetRequest) []remoteTargetChoice {
	store, err := webuicontrolplaneapi.ListProfiles(context.Background(), aiHome)
	if err != nil {
		return nil
	}
	if request.Action == "profiles" {
		return completionProfileChoices(store, request.Current)
	}
	profile := selectCompletionProfile(store, request.Server)
	if profile == nil {
		return nil
	}
	client, err := remoteexecutionapi.New(&http.Client{Timeout: remoteCompletionTimeout}, remoteexecutionapi.Config{
		BaseURL:       textValue(profile["endpoint"]),
		ManagementKey: textValue(profile["managementKey"]),
	})
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteCompletionTimeout)
	defer cancel()
	response, err := client.List(ctx)
	if err != nil {
		return nil
	}
	if serverID := strings.TrimSpace(request.ServerID); serverID != "" && serverID != strings.TrimSpace(response.ServerID) {
		return nil
	}
	choices := remoteInventoryChoices(response.Inventory, request)
	if request.Field == "server-id" && strings.TrimSpace(response.ServerID) != "" {
		value := strings.TrimSpace(response.ServerID)
		if matchesPrefix(value, request.Current) || matchesContains("远端 AIH Server", request.Current) {
			choices = append(choices, remoteTargetChoice{Value: value, Description: "远端 AIH Server", Group: "远程 Server"})
		}
	}
	return choices
}

func selectCompletionProfile(store map[string]any, requested string) map[string]any {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		requested = textValue(store["activeProfileId"])
	}
	for _, profile := range completionProfiles(store) {
		if textValue(profile["id"]) == requested || textValue(profile["name"]) == requested || strings.TrimRight(textValue(profile["endpoint"]), "/") == strings.TrimRight(requested, "/") {
			return profile
		}
	}
	return nil
}

// remoteInventoryChoices derives completion values from the Server fact
// inventory without expanding workspace x harness x account x model candidates.
func remoteInventoryChoices(inventory remoteexecutionapi.InventorySummary, request remoteTargetRequest) []remoteTargetChoice {
	choices := make([]remoteTargetChoice, 0)
	add := func(value, description, group string) {
		value = strings.TrimSpace(value)
		if value == "" || (!matchesPrefix(value, request.Current) && !matchesContains(description, request.Current)) {
			return
		}
		for _, existing := range choices {
			if existing.Value == value {
				return
			}
		}
		choices = append(choices, remoteTargetChoice{Value: value, Description: description, Group: group})
	}
	normalized := func(value string) string { return strings.ToLower(strings.TrimSpace(value)) }
	requestedProvider := normalized(request.Provider)
	requestedHarness := normalized(request.Harness)
	requestedModel := normalized(request.Model)
	requestedAccount := strings.TrimSpace(request.Account)
	runnerProvider := ""
	if requestedHarness != "" {
		for _, runner := range inventory.Runners {
			if normalized(runner.ID) == requestedHarness && strings.TrimSpace(runner.Provider) != "" {
				runnerProvider = normalized(runner.Provider)
				break
			}
		}
	}
	modelProvider := ""
	if requestedModel != "" {
		for _, model := range inventory.Models {
			if model.Effective && (normalized(model.CatalogModelID) == requestedModel || normalized(model.CLIModelName) == requestedModel) {
				modelProvider = normalized(model.Provider)
				break
			}
		}
	}
	providerConstraints := make([]string, 0, 3)
	for _, value := range []string{requestedProvider, runnerProvider, modelProvider} {
		if value != "" {
			providerConstraints = append(providerConstraints, value)
		}
	}
	providerAllowed := func(provider string) bool {
		normalizedProvider := normalized(provider)
		if normalizedProvider == "" {
			return false
		}
		for _, constraint := range providerConstraints {
			if normalizedProvider != constraint {
				return false
			}
		}
		return true
	}
	accountHasModel := func(accountRef, provider string) bool {
		if requestedModel == "" {
			return true
		}
		for _, model := range inventory.Models {
			if model.Effective && model.AccountRef == accountRef && normalized(model.Provider) == normalized(provider) &&
				(normalized(model.CatalogModelID) == requestedModel || normalized(model.CLIModelName) == requestedModel) {
				return true
			}
		}
		return false
	}
	switch request.Field {
	case "workspace":
		for _, item := range inventory.Workspaces {
			if strings.TrimSpace(request.Connection) != "" && item.ConnectionID != request.Connection {
				continue
			}
			add(item.ID, item.Label, "远程 Workspace")
		}
	case "connection":
		for _, item := range inventory.Workspaces {
			if strings.TrimSpace(request.Workspace) != "" && item.ID != request.Workspace {
				continue
			}
			add(item.ConnectionID, item.ConnectionLabel, "远程 SSH Connection")
		}
	case "harness":
		for _, item := range inventory.Runners {
			if strings.TrimSpace(item.Provider) != "" && !providerAllowed(item.Provider) {
				continue
			}
			add(item.ID, "远程 Harness", "远程 Harness")
		}
	case "provider":
		for _, item := range inventory.Runners {
			if providerAllowed(item.Provider) {
				add(item.Provider, "远程 Provider", "远程 Provider")
			}
		}
		for _, item := range inventory.Accounts {
			if providerAllowed(item.Provider) {
				add(item.Provider, "远程 Provider", "远程 Provider")
			}
		}
		for _, item := range inventory.Models {
			if item.Effective && providerAllowed(item.Provider) {
				add(item.Provider, "远程 Provider", "远程 Provider")
			}
		}
	case "account":
		for _, item := range inventory.Accounts {
			if len(providerConstraints) > 0 && !providerAllowed(item.Provider) {
				continue
			}
			if !accountHasModel(item.AccountRef, item.Provider) {
				continue
			}
			add(item.AccountRef, "远程 Account", "远程 Account")
		}
	case "model":
		for _, item := range inventory.Models {
			if !item.Effective {
				continue
			}
			if requestedAccount != "" && item.AccountRef != requestedAccount {
				continue
			}
			if len(providerConstraints) > 0 && !providerAllowed(item.Provider) {
				continue
			}
			add(item.CatalogModelID, "远程 Catalog Model", "远程 Model")
			add(item.CLIModelName, "远程 CLI Model", "远程 Model")
		}
	}
	return choices
}

func completionProfileChoices(store map[string]any, current string) []remoteTargetChoice {
	profiles := completionProfiles(store)
	choices := make([]remoteTargetChoice, 0, len(profiles))
	for _, profile := range profiles {
		id, name := textValue(profile["id"]), textValue(profile["name"])
		if id == "" {
			continue
		}
		description := name
		if description == "" {
			description = textValue(profile["endpoint"])
		}
		if !matchesPrefix(id, current) && !matchesPrefix(name, current) && !matchesContains(description, current) {
			continue
		}
		choices = append(choices, remoteTargetChoice{Value: id, Description: description, Group: "Server Profile"})
	}
	return choices
}

func completionProfiles(store map[string]any) []map[string]any {
	value := store["profiles"]
	switch profiles := value.(type) {
	case []map[string]any:
		return profiles
	case []any:
		result := make([]map[string]any, 0, len(profiles))
		for _, raw := range profiles {
			if profile, ok := raw.(map[string]any); ok {
				result = append(result, profile)
			}
		}
		return result
	default:
		return nil
	}
}

func textValue(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}
