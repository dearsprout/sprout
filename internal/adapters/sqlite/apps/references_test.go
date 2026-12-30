package apps_test

import (
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
)

func TestMergeConnectorAppAndTaskReferences(t *testing.T) {
	group := func(kind string) []chatdata.Card {
		return []chatdata.Card{{Kind: kind, ID: "a"}, {Kind: kind, ID: "b"}, {Kind: kind, ID: "c"}}
	}
	result := transaction.MergeMessageCards(group("connector_connect"), group("app"), group("task"))
	if len(result) != 4 || result[0].Kind != "connector_connect" || result[1].Kind != "app" || result[2].Kind != "task" || result[3].ID != "b" {
		t.Fatalf("unexpected connector/app/task prioritization: %+v", result)
	}
}
