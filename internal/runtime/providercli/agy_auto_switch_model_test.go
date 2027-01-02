package providercli

import (
	"context"
	"testing"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/accounts/agy"
	"github.com/madou1217/ai_home/core/providers"
)

type agyModelCatalogTestStore struct {
	AutoSwitchStore
	rows     []accountapp.AccountOverview
	bindings map[string]accountapp.CredentialBinding
	models   map[string][]accountapp.AccountModel
}

func (s *agyModelCatalogTestStore) ListAccountOverviews(context.Context, accountapp.OverviewQuery) ([]accountapp.AccountOverview, error) {
	return s.rows, nil
}

func (s *agyModelCatalogTestStore) GetCredentialBinding(_ context.Context, ref accountcore.AccountRef) (accountapp.CredentialBinding, error) {
	return s.bindings[ref.String()], nil
}

func (s *agyModelCatalogTestStore) ListAccountStates(context.Context) ([]runtimecore.AccountState, error) {
	return nil, nil
}

func (s *agyModelCatalogTestStore) ListAccountBlocks(context.Context) ([]runtimecore.AccountBlock, error) {
	return nil, nil
}

func (s *agyModelCatalogTestStore) ListAccountModels(_ context.Context, ref accountcore.AccountRef) ([]accountapp.AccountModel, error) {
	return s.models[ref.String()], nil
}

func agyModelTestFixture(t *testing.T, catalog *providers.Catalog, now time.Time, cliID int, email, token string) (accountcore.Account, *agy.OAuthAuth, accountapp.CredentialBinding, accountapp.AccountOverview) {
	t.Helper()
	auth, err := agy.NewNativeOAuthAuth(agy.OAuthInput{
		Email:        email,
		AccessToken:  token,
		RefreshToken: "1//refresh-" + token,
		ExpiresAtMS:  now.Add(time.Hour).UnixMilli(),
		TokenType:    "Bearer",
		AuthMethod:   agy.AuthMethodConsumer,
	})
	if err != nil {
		t.Fatalf("NewNativeOAuthAuth: %v", err)
	}
	account, err := accountcore.NewAccount(catalog, accountcore.NewAccountInput{
		Identity:     auth,
		CLIAccountID: accountcore.CLIAccountID(cliID),
		CreatedAt:    now,
	})
	if err != nil {
		t.Fatalf("NewAccount: %v", err)
	}
	binding, err := accountapp.NewCredentialBinding(account.Ref(), "agy", auth)
	if err != nil {
		t.Fatalf("NewCredentialBinding: %v", err)
	}
	overview, err := accountapp.NewAccountOverview(accountapp.AccountOverviewInput{
		Account:       account,
		HasCredential: true,
		AuthKind:      "oauth",
	})
	if err != nil {
		t.Fatalf("NewAccountOverview: %v", err)
	}
	return account, auth, binding, overview
}

func agyModelRelation(t *testing.T, ref accountcore.AccountRef, model string, now time.Time) accountapp.AccountModel {
	t.Helper()
	entry, err := accountapp.NewAccountModel(accountapp.AccountModelInput{
		AccountRef:        ref,
		ModelID:           model,
		UpstreamAvailable: true,
		ManualPolicy:      accountapp.ModelPolicyInherit,
		UpdatedAt:         now,
	})
	if err != nil {
		t.Fatalf("NewAccountModel(%s): %v", model, err)
	}
	return entry
}

// Regression guard: agy #2 has a smaller model catalog than #1 (no
// gemini-4-neon-*). Auto-switch must not fail over to #2 for a model it
// does not support; doing so caused upstream NOT_FOUND/placeholder errors.
func TestAgyAutoSwitchModelCatalogFiltersUnsupportedAccount(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1700000000, 0).UTC()
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		t.Fatalf("NewCatalog: %v", err)
	}
	acc1, auth1, bind1, overview1 := agyModelTestFixture(t, catalog, now, 1, "one@example.com", "token-one")
	acc2, _, bind2, overview2 := agyModelTestFixture(t, catalog, now, 2, "two@example.com", "token-two")

	const exclusiveModel = "gemini-4-neon-xhigh"
	const sharedModel = "gemini-3.8-flash-tiered"
	nowUTC := now.UTC()
	store := &agyModelCatalogTestStore{
		rows:     []accountapp.AccountOverview{overview1, overview2},
		bindings: map[string]accountapp.CredentialBinding{acc1.Ref().String(): bind1, acc2.Ref().String(): bind2},
		models: map[string][]accountapp.AccountModel{
			acc1.Ref().String(): {agyModelRelation(t, acc1.Ref(), exclusiveModel, nowUTC), agyModelRelation(t, acc1.Ref(), sharedModel, nowUTC)},
			acc2.Ref().String(): {agyModelRelation(t, acc2.Ref(), sharedModel, nowUTC)},
		},
	}
	proxy := &agyAutoSwitchProxy{
		store:           store,
		aiHomeDir:       t.TempDir(),
		pool:            map[string]bool{"agy": true},
		initial:         agyAutoSwitchAccount{providerID: "agy", ref: acc1.Ref(), displayID: "1", token: auth1.AccessToken()},
		current:         agyAutoSwitchAccount{providerID: "agy", ref: acc1.Ref(), displayID: "1", token: auth1.AccessToken()},
		now:             func() time.Time { return now },
		lastUsed:        map[string]int64{acc1.Ref().String(): now.UnixMilli()},
		inMemory:        map[string]autoSwitchCooldown{},
		invalidAccounts: map[string]agyInvalidAccount{},
		blockedModels:   map[string]runtimecore.FailureKind{},
	}

	if _, _, _, ok := proxy.evaluateStoreOverview(ctx, overview2, nil, nil, exclusiveModel, now); ok {
		t.Fatalf("agy #2 must be rejected for %s (not in its model catalog)", exclusiveModel)
	}
	if _, _, _, ok := proxy.evaluateStoreOverview(ctx, overview2, nil, nil, sharedModel, now); !ok {
		t.Fatalf("agy #2 must remain eligible for shared model %s", sharedModel)
	}
	if _, _, _, ok := proxy.evaluateStoreOverview(ctx, overview1, nil, nil, exclusiveModel, now); !ok {
		t.Fatalf("agy #1 must remain eligible for %s", exclusiveModel)
	}

	// After #1 fails for the exclusive model, there is no valid candidate;
	// old behavior incorrectly returned #2 here.
	next, switched, _ := proxy.nextAccount(ctx, acc1.Ref(), exclusiveModel, map[accountcore.AccountRef]bool{acc1.Ref(): true})
	if next.ref != "" || switched {
		t.Fatalf("nextAccount = %+v switched=%v, want no candidate for unsupported model", next, switched)
	}
	next, switched, _ = proxy.nextAccount(ctx, acc1.Ref(), sharedModel, map[accountcore.AccountRef]bool{acc1.Ref(): true})
	if !switched || next.ref != acc2.Ref() {
		t.Fatalf("nextAccount shared = %+v switched=%v, want agy #2", next, switched)
	}
}
