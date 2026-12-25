package zcodeprofile

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/accounts/nativeaccount"
)

type fakeStore struct {
	snapshot    accountapp.CredentialSnapshot
	snapshotErr error
	updated     bool
	casErr      error
	casCalls    int
	casExpected time.Time
	casUserInfo map[string]any
}

func (store *fakeStore) GetCredentialSnapshot(context.Context, accountcore.AccountRef) (accountapp.CredentialSnapshot, error) {
	if store.snapshotErr != nil {
		return accountapp.CredentialSnapshot{}, store.snapshotErr
	}
	return store.snapshot, nil
}

func (store *fakeStore) CompareAndSwapZcodeUserInfo(
	_ context.Context,
	_ accountcore.AccountRef,
	expectedUpdatedAt time.Time,
	userInfo map[string]any,
) (bool, error) {
	store.casCalls++
	store.casExpected = expectedUpdatedAt
	store.casUserInfo = userInfo
	return store.updated, store.casErr
}

func zcodeTestSnapshot(t *testing.T, accessToken string, userInfo map[string]any, updatedAt time.Time) accountapp.CredentialSnapshot {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS512","typ":"JWT"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(
		`{"user_id":"23701694489963901","sub":"23701694489963901","iat":1700000000}`,
	))
	jwt := header + "." + payload + ".signature"
	encodedUserInfo, err := json.Marshal(userInfo)
	if err != nil {
		t.Fatalf("marshal user_info error = %v", err)
	}
	native, err := json.Marshal(map[string]any{
		"credentials": map[string]any{
			"oauth:active_provider":       "bigmodel",
			"oauth:bigmodel:access_token": accessToken,
			"oauth:bigmodel:user_info":    string(encodedUserInfo),
			"zcodejwttoken":               jwt,
		},
	})
	if err != nil {
		t.Fatalf("marshal native error = %v", err)
	}
	envelope, err := json.Marshal(map[string]json.RawMessage{"native_auth_json": native})
	if err != nil {
		t.Fatalf("marshal envelope error = %v", err)
	}
	credential, _, err := nativeaccount.NewDecoder().Decode("zcode", envelope)
	if err != nil {
		t.Fatalf("Decode(zcode) error = %v", err)
	}
	accountRef, err := accountcore.DeriveAccountRef(credential)
	if err != nil {
		t.Fatalf("DeriveAccountRef() error = %v", err)
	}
	snapshot, err := accountapp.NewCredentialSnapshot(accountRef, "zcode", credential, updatedAt)
	if err != nil {
		t.Fatalf("NewCredentialSnapshot() error = %v", err)
	}
	return snapshot
}

func testUserInfo(rawProfile map[string]any) map[string]any {
	return map[string]any{
		"id":          "23701694489963901",
		"username":    "MeaDeo",
		"displayName": "MeaDeo",
		"user_id":     "23701694489963901",
		"email":       "ma****17@126.com",
		"rawProfile":  rawProfile,
	}
}

func TestRefreshMergesCustomerInfoIntoUserInfo(t *testing.T) {
	fixed := time.UnixMilli(1_798_108_900_000).UTC()
	updatedAt := fixed.Add(-time.Hour)
	userInfo := testUserInfo(map[string]any{
		"email":   "ma****17@126.com",
		"name":    "MeaDeo",
		"user_id": "23701694489963901",
	})
	snapshot := zcodeTestSnapshot(t, "bm-access-token", userInfo, updatedAt)

	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		if request.Header.Get("Authorization") != "Bearer bm-access-token" {
			t.Errorf("Authorization = %q", request.Header.Get("Authorization"))
		}
		if request.Header.Get("User-Agent") != "ZCode/2.0" {
			t.Errorf("User-Agent = %q", request.Header.Get("User-Agent"))
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"code":    0,
			"success": true,
			"data": map[string]any{
				"customerNumber": "23701694489963901",
				"customerName":   "MeaDeo",
				"nickName":       "MeaDeo",
				"email":          "full@example.com",
				"phoneNumber":    "+86 185-1234-5678",
				"avatar":         "https://avatar.example/a.png",
			},
		})
	}))
	defer server.Close()

	store := &fakeStore{snapshot: snapshot, updated: true}
	refresher, err := New(store, Options{
		Client:  server.Client(),
		BaseURL: server.URL,
		Now:     func() time.Time { return fixed },
		TTL:     time.Hour,
		Timeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	result, err := refresher.Refresh(context.Background(), snapshot.AccountRef())
	if err != nil || !result.Updated || result.Reason != "profile_merged" {
		t.Fatalf("Refresh() = %#v, %v; want updated profile_merged", result, err)
	}
	if requests.Load() != 1 || store.casCalls != 1 {
		t.Fatalf("requests=%d casCalls=%d, want 1/1", requests.Load(), store.casCalls)
	}
	if !store.casExpected.Equal(snapshot.UpdatedAt()) {
		t.Fatalf("cas expected = %v, want %v", store.casExpected, snapshot.UpdatedAt())
	}
	raw := mapValue(store.casUserInfo["rawProfile"])
	if raw["phoneNumber"] != "18512345678" {
		t.Fatalf("phoneNumber = %#v, want normalized 18512345678", raw["phoneNumber"])
	}
	if raw["email"] != "full@example.com" {
		t.Fatalf("email = %#v, want full email to replace masked email", raw["email"])
	}
	if raw["name"] != "MeaDeo" || raw["user_id"] != "23701694489963901" || raw["avatar"] != "https://avatar.example/a.png" {
		t.Fatalf("rawProfile = %#v", raw)
	}
	if raw["zcodeProfileFetchedAt"] != fixed.UnixMilli() {
		t.Fatalf("fetchedAt = %#v, want %d", raw["zcodeProfileFetchedAt"], fixed.UnixMilli())
	}
	if store.casUserInfo["displayName"] != "MeaDeo" || store.casUserInfo["username"] != "MeaDeo" {
		t.Fatalf("existing display name changed: %#v", store.casUserInfo)
	}
}

func TestRefreshSkipsFreshProfileWithoutRequest(t *testing.T) {
	fixed := time.UnixMilli(1_798_108_900_000).UTC()
	userInfo := testUserInfo(map[string]any{
		"email":                 "ma****17@126.com",
		"name":                  "MeaDeo",
		"zcodeProfileFetchedAt": fixed.Add(-time.Hour).UnixMilli(),
	})
	snapshot := zcodeTestSnapshot(t, "bm-access-token", userInfo, fixed.Add(-2*time.Hour))
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writer.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	store := &fakeStore{snapshot: snapshot, updated: true}
	refresher, err := New(store, Options{
		Client:  server.Client(),
		BaseURL: server.URL,
		Now:     func() time.Time { return fixed },
		TTL:     6 * time.Hour,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	result, err := refresher.Refresh(context.Background(), snapshot.AccountRef())
	if err != nil || !result.Skipped || result.Reason != "fresh" {
		t.Fatalf("Refresh() = %#v, %v; want skipped fresh", result, err)
	}
	if requests.Load() != 0 || store.casCalls != 0 {
		t.Fatalf("requests=%d casCalls=%d, want 0/0", requests.Load(), store.casCalls)
	}
}

func TestRefreshThrottlesFailuresThenRetriesAfterWindow(t *testing.T) {
	fixed := time.UnixMilli(1_798_108_900_000).UTC()
	current := fixed
	userInfo := testUserInfo(map[string]any{
		"name": "MeaDeo",
	})
	snapshot := zcodeTestSnapshot(t, "bm-access-token", userInfo, fixed.Add(-time.Hour))
	var requests atomic.Int32
	var failing atomic.Bool
	failing.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		if failing.Load() {
			writer.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"code":    0,
			"success": true,
			"data": map[string]any{
				"phoneNumber": "131****1636",
				"nickName":    "MeaDeo",
			},
		})
	}))
	defer server.Close()
	store := &fakeStore{snapshot: snapshot, updated: true}
	refresher, err := New(store, Options{
		Client:     server.Client(),
		BaseURL:    server.URL,
		Now:        func() time.Time { return current },
		TTL:        time.Hour,
		FailureTTL: 10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	first, err := refresher.Refresh(context.Background(), snapshot.AccountRef())
	if err != nil || !first.Failed || first.Reason != "http_503" {
		t.Fatalf("first Refresh() = %#v, %v; want failed http_503", first, err)
	}
	second, err := refresher.Refresh(context.Background(), snapshot.AccountRef())
	if err != nil || !second.Skipped || second.Reason != "recent_failure" {
		t.Fatalf("second Refresh() = %#v, %v; want skipped recent_failure", second, err)
	}
	if requests.Load() != 1 {
		t.Fatalf("requests within failure window = %d, want 1", requests.Load())
	}
	failing.Store(false)
	current = fixed.Add(11 * time.Minute)
	third, err := refresher.Refresh(context.Background(), snapshot.AccountRef())
	if err != nil || !third.Updated {
		t.Fatalf("third Refresh() = %#v, %v; want updated after failure window", third, err)
	}
	raw := mapValue(store.casUserInfo["rawProfile"])
	if raw["phoneNumber"] != "131****1636" {
		t.Fatalf("masked phoneNumber = %#v, want 131****1636", raw["phoneNumber"])
	}
	if requests.Load() != 2 {
		t.Fatalf("requests after window = %d, want 2", requests.Load())
	}
}

func TestMergeZcodeCustomerInfoKeepsExistingSpecificFacts(t *testing.T) {
	merged := mergeZcodeCustomerInfo(map[string]any{
		"displayName": "Original",
		"rawProfile": map[string]any{
			"email": "full@example.com",
			"name":  "Original",
		},
	}, map[string]any{
		"email":        "ma****17@126.com",
		"phoneNumber":  "185****5206",
		"nickName":     "API Name",
		"customerName": "API Customer",
	}, 1234)
	raw := mapValue(merged["rawProfile"])
	if raw["email"] != "full@example.com" {
		t.Fatalf("full email downgraded to %#v", raw["email"])
	}
	if raw["name"] != "Original" {
		t.Fatalf("existing name overwritten: %#v", raw["name"])
	}
	if merged["displayName"] != "Original" {
		t.Fatalf("displayName overwritten: %#v", merged["displayName"])
	}
	if raw["phoneNumber"] != "185****5206" {
		t.Fatalf("phoneNumber = %#v, want 185****5206", raw["phoneNumber"])
	}
}

func TestRefreshSkipsNonBigModelAndMissingToken(t *testing.T) {
	fixed := time.UnixMilli(1_798_108_900_000).UTC()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS512","typ":"JWT"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(
		`{"user_id":"23701694489963901","sub":"23701694489963901","iat":1700000000}`,
	))
	jwt := header + "." + payload + ".signature"
	for _, testCase := range []struct {
		name       string
		region     string
		token      string
		wantReason string
	}{
		{name: "not_bigmodel", region: "zai", token: "zai-token", wantReason: "not_bigmodel"},
		{name: "missing_token", region: "bigmodel", token: "", wantReason: "missing_access_token"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			native, err := json.Marshal(map[string]any{
				"credentials": map[string]any{
					"oauth:active_provider":       testCase.region,
					"oauth:bigmodel:access_token": testCase.token,
					"oauth:zai:access_token":      testCase.token,
					"zcodejwttoken":               jwt,
				},
			})
			if err != nil {
				t.Fatalf("marshal native error = %v", err)
			}
			envelope, _ := json.Marshal(map[string]json.RawMessage{"native_auth_json": native})
			credential, _, err := nativeaccount.NewDecoder().Decode("zcode", envelope)
			if err != nil {
				t.Fatalf("Decode(zcode) error = %v", err)
			}
			accountRef, _ := accountcore.DeriveAccountRef(credential)
			snapshot, _ := accountapp.NewCredentialSnapshot(accountRef, "zcode", credential, fixed.Add(-time.Hour))

			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				writer.WriteHeader(http.StatusInternalServerError)
			}))
			defer server.Close()
			store := &fakeStore{snapshot: snapshot, updated: true}
			refresher, err := New(store, Options{
				Client:  server.Client(),
				BaseURL: server.URL,
				Now:     func() time.Time { return fixed },
				TTL:     time.Hour,
			})
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}
			result, err := refresher.Refresh(context.Background(), accountRef)
			if err != nil || !result.Skipped || result.Reason != testCase.wantReason {
				t.Fatalf("Refresh() = %#v, %v; want skipped %s", result, err, testCase.wantReason)
			}
			if requests.Load() != 0 {
				t.Fatalf("requests = %d, want 0", requests.Load())
			}
		})
	}
}
