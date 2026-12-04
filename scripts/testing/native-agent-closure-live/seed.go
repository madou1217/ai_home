package main

import (
	"context"
	"encoding/json"
	"fmt"
	app "github.com/madou1217/ai_home/application/accounts"
	acct "github.com/madou1217/ai_home/core/accounts"
	codex "github.com/madou1217/ai_home/core/accounts/codex"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"os"
	"strconv"
	"time"
)

func v[T any](x T, e error) T {
	if e != nil {
		panic(e)
	}
	return x
}
func must(e error) {
	if e != nil {
		panic(e)
	}
}
func main() {
	ctx := context.Background()
	home, upstream := os.Args[1], os.Args[2]
	port := v(strconv.Atoi(os.Args[3]))
	cat := v(providers.NewCatalog(providers.BuiltinManifest()))
	s := v(sqliteaccount.Open(ctx, sqliteaccount.OpenOptions{AIHomeDir: home, Catalog: cat}))
	defer s.Close()
	cred := v(codex.NewAPIKeyAuth(codex.APIKeyInput{APIKey: "fixture-client-0123456789abcdef0123456789abcdef", BaseURL: upstream}))
	ref := v(acct.DeriveAccountRef(cred))
	at := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Hour)
	account := v(acct.RestoreAccount(cat, acct.RestoreAccountInput{Ref: ref, ProviderID: "codex", CLIAccountID: 44, Enabled: true, CreatedAt: at, UpdatedAt: at}))
	must(s.Register(ctx, v(app.NewRegistration(account, cred, at))))
	cfg := v(appstate.OpenServerConfigStore(home))
	must(cfg.UpdateServerConfig(ctx, func(string, bool) (string, error) {
		b, e := json.Marshal(map[string]any{"host": "127.0.0.1", "port": port})
		return string(b), e
	}))
	fmt.Println(ref.String())
}
