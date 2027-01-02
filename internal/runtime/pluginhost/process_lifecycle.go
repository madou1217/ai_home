package pluginhost

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/pluginerr"
)

// Lifecycle v1 requires an explicit {ok:true}. Older permissive acknowledgements
// such as {"state":"retiring"} are not proof that write locks were released.
func lifecycleAccepted(raw json.RawMessage) bool {
	var reply struct {
		OK *bool `json:"ok"`
	}
	return json.Unmarshal(raw, &reply) == nil && reply.OK != nil && *reply.OK
}

// Process lifecycle v1 is opt-in, and is not sent to the shared Node host.
// A successful retiring acknowledgement means exclusive state has been
// handed back. On timeout force reaping *before* notifying the successor.
func notifyProcesses(snapshot GenerationSnapshot, method string) error {
	var host *ProcessHost
	switch h := snapshot.host.(type) {
	case *HybridHost:
		host = h.process
	case *ProcessHost:
		host = h
	default:
		return nil
	}
	host.mu.Lock()
	procs := host.generations[snapshot.Generation].procs
	host.mu.Unlock()
	var wg sync.WaitGroup
	failed := make(chan struct{}, len(procs))
	for _, proc := range procs {
		if !proc.lifecycle {
			continue
		}
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var err error
			if proc.bridge != nil && method == "retiring" {
				err = proc.bridge.lifecycle(ctx, method) // Original native drain before plugin ACK.
			}
			var raw json.RawMessage
			if err == nil {
				raw, err = proc.call(ctx, method, map[string]any{"generation": snapshot.Generation})
			}
			if err == nil && lifecycleAccepted(raw) {
				if proc.bridge == nil || method != "published" || proc.bridge.lifecycle(ctx, method) == nil {
					return
				}
			}
			proc.stop()
			failed <- struct{}{}
		})
	}
	wg.Wait()
	if len(failed) > 0 {
		return pluginerr.New("plugin_lifecycle_failed", "插件未确认生命周期切换（已强制终止进程）："+method)
	}
	return nil
}
