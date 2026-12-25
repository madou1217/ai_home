package identityderive

import (
	"encoding/json"
	"testing"
)

func buildCredential(t *testing.T, provider string, userInfo map[string]any) []byte {
	t.Helper()
	encodedUserInfo, err := json.Marshal(userInfo)
	if err != nil {
		t.Fatalf("marshal user_info error = %v", err)
	}
	credentials := map[string]any{
		"oauth:active_provider": provider,
		"zcodejwttoken":         "secret-jwt-token",
	}
	if provider == "bigmodel" {
		credentials["oauth:bigmodel:access_token"] = "secret-access-token"
		credentials["oauth:bigmodel:user_info"] = string(encodedUserInfo)
	} else {
		credentials["oauth:zai:access_token"] = "secret-access-token"
		credentials["oauth:zai:user_info"] = string(encodedUserInfo)
	}
	document, err := json.Marshal(map[string]any{
		"native_auth_json": map[string]any{"credentials": credentials},
	})
	if err != nil {
		t.Fatalf("marshal credential error = %v", err)
	}
	return document
}

func TestNormalizePhone(t *testing.T) {
	for _, testCase := range []struct {
		input string
		want  string
	}{
		{input: "18512345678", want: "18512345678"},
		{input: "+86 185-1234-5678", want: "18512345678"},
		{input: "8618512345678", want: "18512345678"},
		{input: "185****5206", want: "185****5206"},
		{input: "+86 131****1636", want: "131****1636"},
		{input: "86131****1636", want: "131****1636"},
		{input: "abc", want: ""},
	} {
		if got := NormalizePhone(testCase.input); got != testCase.want {
			t.Errorf("NormalizePhone(%q) = %q, want %q", testCase.input, got, testCase.want)
		}
	}
}

func TestDeriveParsesEmbeddedPhoneNumber(t *testing.T) {
	credential := buildCredential(t, "bigmodel", map[string]any{
		"username":    "MeaDeo",
		"displayName": "MeaDeo",
		"email":       "ma****17@126.com",
		"rawProfile": map[string]any{
			"phoneNumber": "185****5206",
			"email":       "ma****17@126.com",
			"name":        "MeaDeo",
		},
	})
	identity, ok := Derive(credential)
	if !ok {
		t.Fatal("Derive() ok = false, want true for embedded phoneNumber")
	}
	if identity.Phone != "185****5206" {
		t.Fatalf("Phone = %q, want masked phone preserved", identity.Phone)
	}
	if identity.Email != "ma****17@126.com" || identity.Nickname != "MeaDeo" {
		t.Fatalf("identity = %#v", identity)
	}
}

func TestDeriveParsesZaiPhoneLocalEmailAsPhone(t *testing.T) {
	credential := buildCredential(t, "zai", map[string]any{
		"user_id": "be3d750d-0000-4000-8000-000000000001",
		"email":   "18512345678@phone.local",
		"name":    "旅行者0378",
	})
	identity, ok := Derive(credential)
	if !ok {
		t.Fatal("Derive() ok = false, want true for phone.local email")
	}
	if identity.Phone != "18512345678" {
		t.Fatalf("Phone = %q, want 18512345678", identity.Phone)
	}
	if identity.Email != "" {
		t.Fatalf("Email = %q, want empty for synthetic phone.local email", identity.Email)
	}
}

func TestDeriveParsesEmbeddedZcodeBigModelUserInfo(t *testing.T) {
	credential := buildCredential(t, "bigmodel", map[string]any{
		"id":          "23701694489963901",
		"username":    "MeaDeo",
		"displayName": "MeaDeo",
		"user_id":     "23701694489963901",
		"email":       "ma****17@126.com",
		"rawProfile": map[string]any{
			"email": "ma****17@126.com",
			"name":  "MeaDeo",
		},
	})
	identity, ok := Derive(credential)
	if !ok {
		t.Fatal("Derive() ok = false, want true for embedded bigmodel user_info")
	}
	if identity.Email != "ma****17@126.com" {
		t.Fatalf("Email = %q, want masked upstream email", identity.Email)
	}
	if identity.Nickname != "MeaDeo" || identity.DisplayName != "MeaDeo" {
		t.Fatalf("identity = %#v, want nickname/displayName MeaDeo", identity)
	}
	if identity.Phone != "" {
		t.Fatalf("Phone = %q, want empty (no phone in user_info)", identity.Phone)
	}
}

func TestDeriveParsesEmbeddedZcodeZaiUserInfo(t *testing.T) {
	credential := buildCredential(t, "zai", map[string]any{
		"user_id": "be3d750d-0000-4000-8000-000000000001",
		"email":   "madou1217@126.com",
		"name":    "Deo Mea",
	})
	identity, ok := Derive(credential)
	if !ok {
		t.Fatal("Derive() ok = false, want true for embedded zai user_info")
	}
	if identity.Email != "madou1217@126.com" {
		t.Fatalf("Email = %q, want madou1217@126.com", identity.Email)
	}
	if identity.Nickname != "Deo Mea" || identity.DisplayName != "Deo Mea" {
		t.Fatalf("identity = %#v, want nickname/displayName Deo Mea", identity)
	}
}
