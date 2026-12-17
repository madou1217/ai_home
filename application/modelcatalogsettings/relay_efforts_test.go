package modelcatalogsettings

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestRelayEffortsRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want *[]string
		bad  bool
	}{
		{`null`, nil, false}, {`[]`, &[]string{}, false}, {`["high","xhigh","max"]`, &[]string{"high", "xhigh", "max"}, false},
		{`["invalid"]`, nil, true}, {`["high","high"]`, nil, true}, {`"high"`, nil, true}, {`[null]`, nil, true},
	} {
		got, err := ParseRelayEfforts(json.RawMessage(tc.raw))
		if (err != nil) != tc.bad || (!tc.bad && !reflect.DeepEqual(got, tc.want)) {
			t.Fatalf("%s -> %v, %v", tc.raw, got, err)
		}
	}
	for _, raw := range []string{`null`, `[]`, `["xhigh"]`} {
		settings := Normalize(`{"accountModels":[{"id":"gpt-5","provider":"codex","accountRef":"acct_0123456789abcdef0123","relayEfforts":` + raw + `}]}`)
		encoded, err := json.Marshal(settings)
		if err != nil {
			t.Fatal(err)
		}
		result := Normalize(string(encoded))
		if len(result.AccountModels) != 1 || !reflect.DeepEqual(settings.AccountModels[0].RelayEfforts, result.AccountModels[0].RelayEfforts) {
			t.Fatalf("lost effort policy: %s", encoded)
		}
	}
}
