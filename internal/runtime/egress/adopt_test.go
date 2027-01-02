//go:build !no_builtin_engines

package egress

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type adoptTestEnv struct {
	dir       string
	rig       *mockMihomoRig
	mixedPort int
	probePort int
	laneBase  int

	mu     sync.Mutex
	alive  map[int]bool
	killed []int
}

func newAdoptTestEnv(t *testing.T) *adoptTestEnv {
	t.Helper()
	dir := t.TempDir()
	writeExecutablePlaceholder(t, filepath.Join(dir, "tools", "mihomo"), 64)
	writeFakeProxyPoolNodes(t, dir, []map[string]any{
		{"id": "n1", "name": "US-Alpha", "protocol": "trojan", "server": "us-alpha.example.com", "port": 443, "password": "pw1"},
		{"id": "n2", "name": "JP-Beta", "protocol": "trojan", "server": "jp-beta.example.com", "port": 443, "password": "pw2"},
	})
	return &adoptTestEnv{
		dir:       dir,
		rig:       newMockMihomoRig(t, dir, false),
		mixedPort: reserveLoopbackPort(t),
		probePort: reserveLoopbackPort(t),
		laneBase:  reserveLoopbackPort(t),
		alive:     map[int]bool{},
	}
}

func (env *adoptTestEnv) setAlive(pid int, alive bool) {
	env.mu.Lock()
	env.alive[pid] = alive
	env.mu.Unlock()
}

func (env *adoptTestEnv) pidAlive(pid int) bool {
	env.mu.Lock()
	defer env.mu.Unlock()
	return env.alive[pid]
}

func (env *adoptTestEnv) killPID(pid int) error {
	env.mu.Lock()
	env.killed = append(env.killed, pid)
	env.alive[pid] = false
	env.mu.Unlock()
	if pid == 50001 || pid == 50002 || pid == 50003 {
		env.rig.stopListening()
	}
	return nil
}

func (env *adoptTestEnv) killedPIDs() []int {
	env.mu.Lock()
	defer env.mu.Unlock()
	return append([]int(nil), env.killed...)
}

func (env *adoptTestEnv) newManager(ownerPID int, spawned *atomic.Int32, corePIDs []int) *Manager {
	return NewManager(ManagerOptions{
		AIHomeDir:            env.dir,
		MixedPort:            env.mixedPort,
		ControllerPort:       env.rig.port,
		ProbePort:            env.probePort,
		LaneSlots:            2,
		LanePortBase:         env.laneBase,
		StartupTimeout:       1500 * time.Millisecond,
		StartupPollInterval:  5 * time.Millisecond,
		ReapTimeout:          200 * time.Millisecond,
		StartRetryBackoff:    10 * time.Millisecond,
		DisableSwitchSettle:  true,
		DisableProbeLoop:     true,
		DisableAutoDirectGeo: true,
		OwnerPID:             ownerPID,
		PIDAlive:             env.pidAlive,
		KillPID:              env.killPID,
		InterfacesFunc: func() ([]NetInterfaceEntry, error) {
			return []NetInterfaceEntry{{Name: "en0", IPv4: []string{"192.168.1.50"}}}, nil
		},
		SpawnCore: func(ctx context.Context, binaryPath string, args []string) (CoreProcess, error) {
			if err := env.rig.startListening(); err != nil {
				return nil, err
			}
			n := int(spawned.Add(1))
			pid := corePIDs[n-1]
			env.setAlive(pid, true)
			return newFakeCoreProcess(pid, func() {
				env.setAlive(pid, false)
				env.rig.stopListening()
			}), nil
		},
	})
}

func TestRestartHandoffMarkerExpiryAndClear(t *testing.T) {
	dir := t.TempDir()
	if restartHandoffRequested(dir, time.Now()) {
		t.Fatal("无标记时不应请求重启交接")
	}
	if err := WriteRestartHandoff(dir, time.Minute); err != nil {
		t.Fatalf("WriteRestartHandoff: %v", err)
	}
	now := time.Now()
	if !restartHandoffRequested(dir, now) {
		t.Fatal("未过期的交接标记应生效")
	}
	if restartHandoffRequested(dir, now.Add(2*time.Minute)) {
		t.Fatal("过期的交接标记必须失效")
	}
	if err := ClearRestartHandoff(dir); err != nil {
		t.Fatalf("ClearRestartHandoff: %v", err)
	}
	if restartHandoffRequested(dir, now) {
		t.Fatal("清理后不应请求重启交接")
	}
}

func TestPoolHandoffAdoptsRunningCoreAcrossServerRestart(t *testing.T) {
	env := newAdoptTestEnv(t)
	ctx := context.Background()

	env.setAlive(1001, true)
	var spawns atomic.Int32
	mgr1 := env.newManager(1001, &spawns, []int{50001, 50002, 50003})
	res1 := mgr1.StartPool(ctx)
	if !res1.OK || res1.NodeCount != 2 || spawns.Load() != 1 {
		t.Fatalf("first StartPool failed: res=%+v spawns=%d", res1, spawns.Load())
	}
	before, err := ReadPoolStateFile(env.dir)
	if err != nil || before == nil || before.OwnerPID != 1001 || before.CorePID != 50001 {
		t.Fatalf("initial state invalid: state=%+v err=%v", before, err)
	}

	// 服务重启：旧服务保留内核退出，新服务接管同一个 corePid。
	if err := WriteRestartHandoff(env.dir, time.Minute); err != nil {
		t.Fatalf("WriteRestartHandoff: %v", err)
	}
	if err := mgr1.Close(); err != nil {
		t.Fatalf("mgr1.Close: %v", err)
	}
	if !env.pidAlive(50001) {
		t.Fatal("重启交接不应终止运行中的出口池内核")
	}
	if _, err := os.Stat(filepath.Join(env.dir, "run", "egress-pool", "state.json")); err != nil {
		t.Fatalf("重启交接应保留 state.json: %v", err)
	}
	// 源文件每次启动都会被重写：只改 mtime、节点内容不变时仍必须接管，
	// 并把 SourceRevision 对齐到新值（否则车道解析会判 generation 失效）。
	bumped := time.Now().Add(time.Second)
	if err := os.Chtimes(filepath.Join(env.dir, "proxy-pool.json"), bumped, bumped); err != nil {
		t.Fatalf("bump proxy-pool.json mtime: %v", err)
	}

	env.setAlive(1001, false)
	env.setAlive(1002, true)
	mgr2 := env.newManager(1002, &spawns, []int{50001, 50002, 50003})
	defer func() { _ = mgr2.Close() }()
	res2 := mgr2.StartPool(ctx)
	if !res2.OK || res2.NodeCount != 2 {
		t.Fatalf("adopted StartPool failed: %+v", res2)
	}
	if spawns.Load() != 1 {
		t.Fatalf("接管已有内核不应重新 spawn，spawns=%d", spawns.Load())
	}
	if !mgr2.IsPoolReady() {
		t.Fatal("接管后出口池应立即可用")
	}
	after, err := ReadPoolStateFile(env.dir)
	if err != nil || after == nil {
		t.Fatalf("read adopted state: %v", err)
	}
	if after.OwnerPID != 1002 || after.CorePID != 50001 || after.StartedAt != before.StartedAt || after.Secret != before.Secret {
		t.Fatalf("接管后应只切换 ownerPid，实际 before=%+v after=%+v", before, after)
	}
	if len(env.killedPIDs()) != 0 {
		t.Fatalf("接管期间不应结束内核，killed=%v", env.killedPIDs())
	}

	// 真正的停止（无交接标记）必须终止接管的内核并清理状态。
	if err := ClearRestartHandoff(env.dir); err != nil {
		t.Fatalf("ClearRestartHandoff: %v", err)
	}
	if err := mgr2.Close(); err != nil {
		t.Fatalf("mgr2.Close: %v", err)
	}
	if env.pidAlive(50001) {
		t.Fatal("无交接标记的 Close 应终止接管内核")
	}
	killed := env.killedPIDs()
	if len(killed) != 1 || killed[0] != 50001 {
		t.Fatalf("expected adopted core 50001 killed, got %v", killed)
	}
	if _, err := os.Stat(filepath.Join(env.dir, "run", "egress-pool", "state.json")); !os.IsNotExist(err) {
		t.Fatalf("停止后应清理 state.json, err=%v", err)
	}
}

func TestPoolHandoffStopsCoreWithoutMarkerAndRebuildsOnFingerprintChange(t *testing.T) {
	env := newAdoptTestEnv(t)
	ctx := context.Background()

	// 没有交接标记时，Close 必须像以前一样停止内核（避免 stop 泄漏进程）。
	env.setAlive(1001, true)
	var spawns atomic.Int32
	mgr1 := env.newManager(1001, &spawns, []int{50001, 50002, 50003})
	if res := mgr1.StartPool(ctx); !res.OK {
		t.Fatalf("StartPool failed: %+v", res)
	}
	if err := mgr1.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if env.pidAlive(50001) || spawns.Load() != 1 {
		t.Fatalf("无标记 Close 应停止内核, alive=%v spawns=%d", env.pidAlive(50001), spawns.Load())
	}

	// 节点指纹变化时不得接管旧内核，应回收后重建。
	env.setAlive(1002, true)
	mgr2 := env.newManager(1002, &spawns, []int{50001, 50002, 50003})
	if res := mgr2.StartPool(ctx); !res.OK {
		t.Fatalf("second StartPool failed: %+v", res)
	}
	before, err := ReadPoolStateFile(env.dir)
	if err != nil || before == nil || before.CorePID != 50002 {
		t.Fatalf("second start state invalid: %+v err=%v", before, err)
	}
	if err := WriteRestartHandoff(env.dir, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := mgr2.Close(); err != nil {
		t.Fatal(err)
	}
	if !env.pidAlive(50002) {
		t.Fatal("handoff should keep core alive")
	}

	// 修改节点集合 → engine fingerprint 改变。
	writeFakeProxyPoolNodes(t, env.dir, []map[string]any{
		{"id": "n1", "name": "US-Alpha", "protocol": "trojan", "server": "us-alpha.example.com", "port": 443, "password": "pw1"},
		{"id": "n3", "name": "SG-Gamma", "protocol": "trojan", "server": "sg-gamma.example.com", "port": 443, "password": "pw3"},
	})
	env.setAlive(1002, false)
	env.setAlive(1003, true)
	mgr3 := env.newManager(1003, &spawns, []int{50001, 50002, 50003})
	defer func() { _ = mgr3.Close() }()
	res := mgr3.StartPool(ctx)
	if !res.OK {
		t.Fatalf("third StartPool failed: %+v", res)
	}
	rebuilt, err := ReadPoolStateFile(env.dir)
	if err != nil || rebuilt == nil {
		t.Fatalf("read rebuilt state: %v", err)
	}
	if rebuilt.OwnerPID != 1003 || rebuilt.CorePID != 50003 || spawns.Load() != 3 {
		body, _ := json.Marshal(rebuilt)
		t.Fatalf("指纹变化应回收旧内核并重建: state=%s spawns=%d", body, spawns.Load())
	}
	if env.pidAlive(50002) {
		t.Fatal("旧内核应已被回收")
	}
}
