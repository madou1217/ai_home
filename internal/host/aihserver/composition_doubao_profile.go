package aihserver

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/accountprojection"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	doubaoprofileprobe "github.com/madou1217/ai_home/internal/adapters/doubao/profileprobe"
	doubaostorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/doubao"
	"github.com/madou1217/ai_home/internal/runtime/mackeychain"
)

// startDoubaoProfileRefresh 在服务启动后异步补全尚为占位名（如 "豆包 <uid>"）的已有豆包账号真实名称。
//
// 不阻塞服务启动与账号列表首帧；已拥有真实账号名的账号直接跳过，零额外开销。
func startDoubaoProfileRefresh(
	ctx context.Context,
	aiHomeDir string,
	store *sqliteaccount.Store,
) {
	if ctx == nil || store == nil || strings.TrimSpace(aiHomeDir) == "" {
		return
	}
	go func() {
		accounts, err := store.ListStatusAccounts(ctx)
		if err != nil {
			return
		}
		materializer := doubaostorage.Materializer{}
		hostHomeDir := mackeychain.RealOSHomeDir()
		for _, account := range accounts {
			if ctx.Err() != nil {
				return
			}
			if account.ProviderID() != doubaostorage.ProviderID {
				continue
			}
			snapshot, snapErr := store.GetCredentialSnapshot(ctx, account.Ref())
			if snapErr != nil {
				continue
			}
			native, ok := snapshot.Credential().(*accountcore.NativeCredential)
			if !ok || native == nil {
				continue
			}
			payload, parseErr := doubaostorage.ParseSessionPayload(native.Payload())
			if parseErr != nil || !doubaoprofileprobe.NeedsDisplayNameEnrichment(payload.DisplayName, payload.Subject) {
				continue
			}
			rootDir := filepath.Join(aiHomeDir, "run", "auth-projections", doubaostorage.ProviderID, account.Ref().String())
			if mkErr := os.MkdirAll(rootDir, 0o700); mkErr != nil {
				continue
			}
			if resolved, rerr := filepath.EvalSymlinks(rootDir); rerr == nil && strings.TrimSpace(resolved) != "" {
				rootDir = filepath.Clean(resolved)
			}
			probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			writes, matErr := materializer.Materialize(probeCtx, accountprojection.Request{
				ProviderID:  doubaostorage.ProviderID,
				HostHomeDir: hostHomeDir,
				Credential:  native,
			}, doubaostorage.Policy(), rootDir)
			if matErr == nil {
				for _, item := range writes {
					if strings.TrimSpace(item.Path) == "" {
						continue
					}
					_ = os.MkdirAll(filepath.Dir(item.Path), 0o700)
					mode := item.Mode
					if mode == 0 {
						mode = 0o600
					}
					_ = os.WriteFile(item.Path, item.Data, mode)
				}
				if name := doubaoprofileprobe.ProbeAccountName(probeCtx, rootDir); name != "" {
					if updated, upErr := store.UpdateDoubaoDisplayName(probeCtx, account.Ref(), name); upErr == nil && updated {
						log.Printf("[doubao] 已补全账号真实展示名: account=%s name=%s", account.Ref().String(), name)
					}
				}
			}
			cancel()
		}
	}()
}
