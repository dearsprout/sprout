package process

import (
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"

	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	"testing"
	"time"
)

func TestDecodeControlOperationFields(t *testing.T) {
	for _, tc := range []struct {
		name, args string
		valid      bool
	}{
		{"process.list", "{}", true}, {"process.list", `{"session_id":"x"}`, false},
		{"process.poll", `{"session_id":"x"}`, true}, {"process.poll", `{"session_id":"x","timeout":120001}`, true},
		{"process.poll", `{"session_id":"x","timeout":1.5}`, false}, {"process.poll", `{"session_id":"x","timeout":null}`, false},
		{"process.write", `{"session_id":"x","data":" \n","eof":true}`, true}, {"process.write", `{"session_id":"x","data":""}`, true},
		{"process.write", `{"session_id":"x"}`, false}, {"process.write", `{"session_id":"x","data":null}`, false},
		{"process.send_keys", `{"session_id":"x","keys":["enter"]}`, true}, {"process.send_keys", `{"session_id":"x","keys":["not-a-key"]}`, false},
		{"process.kill", `{"session_id":"x","agent_id":"someone"}`, false}, {"process.clear", "null", false},
	} {
		t.Run(tc.name+tc.args, func(t *testing.T) {
			r, e := processdata.DecodeControl(rttool.Call{ToolCall: llm.ToolCall{Arguments: tc.args, ID: "c", Name: tc.name}})
			if (e == nil) != tc.valid {
				t.Fatal(r, e)
			}
			if tc.name == "process.poll" && tc.args == `{"session_id":"x"}` && r.Timeout != time.Second {
				t.Fatal("default timeout", r.Timeout)
			}
		})
	}
}
