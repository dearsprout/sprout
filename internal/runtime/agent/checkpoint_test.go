package agent

import (
	"encoding/json"
	"testing"
)

// The pre-driver encoding is also the current encoding for the built-in engine.
func TestBuiltinCheckpointBytes(t *testing.T) {
	const encoded = `{"Completed":false,"StartedAt":"0001-01-01T00:00:00Z","Model":"m","Versions":null,"Contract":"","Attempts":0,"Corrections":0,"DiscoverySteps":0,"StepFloor":0,"Finalizing":false,"FinalAttempts":0,"Offsets":null,"Version":1,"AgentDigest":"","ItemSeq":0,"Pending":null,"InFlight":null,"Inference":{"Attempt":0,"Retries":0,"Visible":false,"Active":true,"Recovery":{}},"Steps":0,"ToolCalls":0,"Usage":{"InputTokens":0,"CachedInputTokens":0,"OutputTokens":0,"ReasoningTokens":0},"InboxSeq":0}`
	var cp Checkpoint
	if err := json.Unmarshal([]byte(encoded), &cp); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(cp)
	if err != nil || string(raw) != encoded || cp.Runtime != "" || cp.Resume != nil {
		t.Fatalf("checkpoint encoding changed %s, %v", raw, err)
	}
}
