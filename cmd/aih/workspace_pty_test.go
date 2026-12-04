package main

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func TestBindOwnedPTYAuthorityCarriesCompleteIdentity(t *testing.T) {
	journalID := uuid.NewString()
	request := p.RemoteExecStartRequest{ID: uuid.NewString(), Executable: "sh"}
	if err := bindOwnedPTYAuthority(&request, journalID, "cn-connector-123", "1000011:48afe695"); err != nil {
		t.Fatal(err)
	}
	if request.AuthorityJournal != journalID {
		t.Fatalf("journal = %q, want %q", request.AuthorityJournal, journalID)
	}
	if request.ConnectorID != "cn-connector-123" {
		t.Fatalf("connector = %q", request.ConnectorID)
	}
	if request.RootIdentity != "1000011:48afe695" {
		t.Fatalf("root identity = %q", request.RootIdentity)
	}
}

func TestBindOwnedPTYAuthorityRejectsIncompleteOrUnsafeIdentity(t *testing.T) {
	validJournal := uuid.NewString()
	tests := []struct {
		name, journal, connector, root string
	}{
		{name: "missing journal"},
		{name: "non canonical journal", journal: strings.ToUpper(validJournal), connector: "cn-1", root: "root"},
		{name: "missing connector", journal: validJournal, root: "root"},
		{name: "missing root", journal: validJournal, connector: "cn-1"},
		{name: "connector whitespace", journal: validJournal, connector: "  ", root: "root"},
		{name: "connector control", journal: validJournal, connector: "cn-1\n", root: "root"},
		{name: "root control", journal: validJournal, connector: "cn-1", root: "root\x00id"},
		{name: "connector too long", journal: validJournal, connector: strings.Repeat("c", 257), root: "root"},
		{name: "root too long", journal: validJournal, connector: "cn-1", root: strings.Repeat("r", 4097)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := p.RemoteExecStartRequest{}
			if err := bindOwnedPTYAuthority(&request, test.journal, test.connector, test.root); err == nil {
				t.Fatal("expected invalid owned PTY authority to be rejected")
			}
			if request.AuthorityJournal != "" || request.ConnectorID != "" || request.RootIdentity != "" {
				t.Fatalf("rejected authority must not partially bind request: %+v", request)
			}
		})
	}
}
