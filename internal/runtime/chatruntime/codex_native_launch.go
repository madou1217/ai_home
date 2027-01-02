package chatruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/codexagents"
	"github.com/madou1217/ai_home/internal/runtime/codexgateway"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
	"github.com/madou1217/ai_home/internal/runtime/providercli/sessionchat"
)

// prepareCodexAccountLaunch binds app-server to the same account strategy and
// private configuration used by native CLI launches. Named accounts must never
// inherit the server's credentials or silently fall back to the official API.
func (s *Service) prepareCodexAccountLaunch(ctx context.Context, opts *CodexDriverOptions) (prepareErr error) {
	runner := execNativeTurnRunner{launchPreparer: s.opts.NativeLaunchPreparer}
	plan, err := runner.prepareNativeLaunch(ctx, NativeRunRequest{
		Provider: "codex", AccountRef: opts.Session.ExecutionAccountRef,
	}, sessionchat.Command{
		CommandName: "codex",
		Args:        []string{"app-server", "--listen", "stdio://", "-c", "thread_unload_delay_secs=0"},
	})
	if err != nil {
		return err
	}
	prepared := false
	defer func() {
		if !prepared {
			prepareErr = errors.Join(prepareErr, releaseNativeLaunch(ctx, plan))
		}
	}()
	binary := strings.TrimSpace(opts.ExecutablePath)
	if binary == "" {
		binary = plan.BinaryName
	}
	executable, err := providercli.ResolveBinary("codex", binary)
	if err != nil {
		return err
	}
	opts.ExecutablePath = executable
	opts.Args = append([]string(nil), plan.Args...)
	opts.Env = append([]string(nil), plan.Env...)
	// The driver owns this prepared process and captures refreshed credentials
	// after it exits; a per-session release must not retire another pool lease.
	opts.Pool = nil
	opts.ReleaseLaunch = plan.Release
	opts.captures = &s.codexCaptures
	if err = s.applyRequirementLocalRelay(ctx, opts); err != nil {
		return err
	}
	if requirementStage(opts.Session) == nil {
		s.applyCodexAgentsArgs(ctx, opts, opts.Session.ExecutionAccountRef, detectCodexAppServerDriveMode(opts.Args))
	}
	opts.privateStage = requirementStage(opts.Session) != nil && IsPublicAccountRef(plan.Target.AccountRef) &&
		opts.Runtime.RuntimeScope == plan.Target.AccountRef && opts.Session.ExecutionAccountRef == plan.Target.AccountRef
	prepared = true
	return nil
}

// Requirement stages for relay models (for example deepseek-v4.1-flash-*
// served by Claude relay accounts) execute through the local AIH gateway.
// The account projection and native thread still belong to the fixed stage
// account, while x-account-ref selects the matching local relay account and
// keeps native Codex routing from sending the model to a Codex-only endpoint.
func (s *Service) applyRequirementLocalRelay(ctx context.Context, opts *CodexDriverOptions) error {
	stage := requirementStage(opts.Session)
	if stage == nil || opts.Session == nil || s.opts.AccountStore == nil {
		return nil
	}
	model := strings.TrimSpace(asString(stage["model"]))
	if model == "" || strings.TrimSpace(s.opts.AIHomeDir) == "" {
		return nil
	}
	all, err := s.opts.AccountStore.ListAllAccountModels(ctx)
	if err != nil {
		return NewError("requirement_relay_catalog_unavailable", http.StatusServiceUnavailable, nil)
	}
	refs := make([]string, 0, 4)
	for _, set := range all.Sets {
		if set.ProviderID != "claude" {
			continue
		}
		for _, item := range set.Models {
			if item.ModelID().String() == model && item.Effective() {
				refs = append(refs, set.AccountRef.String())
				break
			}
		}
	}
	if len(refs) == 0 {
		return nil
	}
	sort.Strings(refs)
	connection, err := codexgateway.Read(ctx, s.opts.AIHomeDir, os.LookupEnv)
	if err != nil || strings.TrimSpace(connection.BaseURL) == "" || strings.TrimSpace(connection.APIKey()) == "" {
		return NewError("requirement_local_relay_unavailable", http.StatusServiceUnavailable, nil)
	}
	provider := "aih_server"
	for _, arg := range opts.Args {
		if strings.HasPrefix(arg, "model_provider=") {
			if value := strings.Trim(strings.TrimPrefix(arg, "model_provider="), "\""); value != "" {
				provider = value
			}
		}
	}
	headerKey := "model_providers." + provider + ".http_headers.X-Account-Ref"
	wsKey := "model_providers." + provider + ".supports_websockets"
	args := make([]string, 0, len(opts.Args)+6)
	headerSet := false
	wsSet := false
	for _, arg := range opts.Args {
		switch {
		case strings.HasPrefix(arg, "model_providers."+provider+".base_url="):
			arg = "model_providers." + provider + ".base_url=" + connection.BaseURL
		case strings.HasPrefix(arg, "openai_base_url="):
			arg = "openai_base_url=" + connection.BaseURL
		case strings.HasPrefix(arg, headerKey+"="):
			arg = headerKey + "=" + refs[0]
			headerSet = true
		case strings.HasPrefix(arg, wsKey+"="):
			arg = wsKey + "=false"
			wsSet = true
		}
		args = append(args, arg)
	}
	// Relay stages over local HTTP /v1/responses: WS upstream can surface raw proxy 403s.
	extra := []string{}
	if !headerSet {
		extra = append(extra, "-c", headerKey+"="+refs[0])
	}
	if !wsSet {
		extra = append(extra, "-c", wsKey+"=false")
	}
	if len(extra) > 0 {
		at := len(args)
		for i, arg := range args {
			if arg == "--listen" {
				at = i
				break
			}
		}
		args = append(append(append([]string(nil), args[:at]...), extra...), args[at:]...)
	}
	opts.Args = args
	env := make([]string, 0, len(opts.Env)+1)
	keySet := false
	for _, entry := range opts.Env {
		switch {
		case strings.HasPrefix(entry, "OPENAI_API_KEY="):
			entry = "OPENAI_API_KEY=" + connection.APIKey()
			keySet = true
		case strings.HasPrefix(entry, "OPENAI_BASE_URL="):
			entry = "OPENAI_BASE_URL=" + connection.BaseURL
		}
		env = append(env, entry)
	}
	if !keySet {
		env = append(env, "OPENAI_API_KEY="+connection.APIKey())
	}
	opts.Env = env
	return nil
}

func detectCodexAppServerDriveMode(args []string) codexagents.DriveMode {
	for _, arg := range args {
		if strings.Contains(arg, "model_provider=aih_server") || strings.Contains(arg, `model_provider="aih_server"`) {
			return codexagents.DriveModeAIHServer
		}
	}
	return codexagents.DriveModeOAuth
}

func requirementOrchestration(session *Session) map[string]any {
	if session == nil {
		return nil
	}
	orch, _ := session.RuntimeBinding["requirementOrchestration"].(map[string]any)
	return orch
}

func (s *Service) applyCodexAgentsArgs(ctx context.Context, opts *CodexDriverOptions, accountRef string, driveMode codexagents.DriveMode) {
	if s == nil || opts == nil || strings.TrimSpace(s.opts.AIHomeDir) == "" {
		return
	}
	var (
		agentArgs []string
		err       error
	)
	if orch := requirementOrchestration(opts.Session); orch != nil {
		mode := strings.ToLower(strings.TrimSpace(asString(orch["mode"])))
		if mode != "custom" {
			return
		}
		var profile codexagents.Profile
		if rawProfile, ok := orch["profile"]; ok && rawProfile != nil {
			b, marshalErr := json.Marshal(rawProfile)
			if marshalErr != nil || json.Unmarshal(b, &profile) != nil {
				return
			}
		} else if rawProfiles, ok := orch["profiles"]; ok && rawProfiles != nil {
			b, marshalErr := json.Marshal(rawProfiles)
			if marshalErr != nil {
				return
			}
			var pair codexagents.ProfilePair
			if json.Unmarshal(b, &pair) != nil {
				return
			}
			profile = pair.ProfileFor(driveMode)
		} else {
			return
		}
		if driveMode == codexagents.DriveModeOAuth {
			fallbackModel := ""
			if opts.Session != nil {
				fallbackModel = strings.TrimSpace(asString(opts.Session.RuntimeBinding["model"]))
			}
			for role, entry := range profile.Agents {
				if entry.Enabled && codexagents.IsCrossProviderModelForOAuth(entry.Model) {
					if fallbackModel != "" && !codexagents.IsCrossProviderModelForOAuth(fallbackModel) {
						entry.Model = fallbackModel
					} else {
						entry.Enabled = false
					}
					profile.Agents[role] = entry
				}
			}
		}
		mat, matErr := codexagents.MaterializeCustom(s.opts.AIHomeDir, "requirements", driveMode, profile)
		if matErr != nil {
			return
		}
		agentArgs = codexagents.BuildCLIArgs(opts.Args, mat)
	} else {
		agentArgs, err = codexagents.ResolveCLIArgs(ctx, s.opts.AIHomeDir, accountRef, driveMode, opts.Args)
	}
	if err != nil || len(agentArgs) == 0 {
		return
	}
	if len(opts.Args) == 0 {
		opts.Args = []string{"app-server", "--listen", "stdio://", "-c", "thread_unload_delay_secs=0"}
	}
	at := len(opts.Args)
	for i, arg := range opts.Args {
		if arg == "--listen" {
			at = i
			break
		}
	}
	next := make([]string, 0, len(opts.Args)+len(agentArgs))
	next = append(next, opts.Args[:at]...)
	next = append(next, agentArgs...)
	next = append(next, opts.Args[at:]...)
	opts.Args = next
}

// A slow exit can outlive actor disposal, but Capture still needs the store.
// Drain before the service closes its dependencies. Late disposals run inline
// instead of registering new work concurrently with Wait.
type codexCaptureGroup struct {
	mu      sync.Mutex
	closing bool
	wg      sync.WaitGroup
}

func (g *codexCaptureGroup) wait() {
	g.mu.Lock()
	g.closing = true
	g.mu.Unlock()
	g.wg.Wait()
}

func (g *codexCaptureGroup) deferCapture(fn func()) {
	if g == nil {
		go fn()
		return
	}
	g.mu.Lock()
	if g.closing {
		g.mu.Unlock()
		fn()
		return
	}
	g.wg.Go(fn)
	g.mu.Unlock()
}

// closePreparedCodexClient waits for the actual process exit before Capture.
// Close has a bounded join, so a slow exit completes Capture asynchronously.
func closePreparedCodexClient(client *CodexAppServerClient, release func(context.Context) error, failureSink func(map[string]any), captures *codexCaptureGroup) {
	_ = client.Close()
	if release == nil {
		return
	}
	// Close has barred future publications. An outstanding dial may still
	// be inside Start; it must reap its unpublished process before Capture.
	client.mu.Lock()
	flight, waitDone := client.connecting, client.waitDone
	client.mu.Unlock()
	capture := func() {
		if err := release(context.Background()); err != nil && failureSink != nil {
			failureSink(map[string]any{"code": "native_launch_capture_failed", "provider": "codex"})
		}
	}
	var dialDone <-chan struct{}
	if flight != nil {
		dialDone = flight.done
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, done := range []<-chan struct{}{dialDone, waitDone} {
		if done == nil {
			continue
		}
		select {
		case <-done:
		case <-ctx.Done():
			captures.deferCapture(func() {
				if dialDone != nil {
					<-dialDone
				}
				if waitDone != nil {
					<-waitDone
				}
				capture()
			})
			return
		}
	}
	capture()
}
