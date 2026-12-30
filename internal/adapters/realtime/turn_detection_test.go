package realtime

import (
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"

	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestTurnDetectionWireAndAcknowledgement(t *testing.T) {
	const openAI = "openai-realtime"
	const serverVAD = `{"type":"server_vad","threshold":0.6,"silence_duration_ms":1100,"prefix_padding_ms":300,"create_response":false,"interrupt_response":false}`
	const omniVAD = `{"type":"server_vad","threshold":0.6,"silence_duration_ms":1100,"prefix_padding_ms":300}`
	const tokenVAD = `{"type":"server_vad","threshold":0.6,"silence_duration_ms":1100}`
	const semantic = `{"type":"semantic_vad","eagerness":"low","create_response":false,"interrupt_response":false}`
	threshold, silence, padding := 0.0, 1200, 0
	custom := TurnDetectionConfig{Threshold: &threshold, SilenceDurationMS: &silence, PrefixPaddingMS: &padding}
	for _, tc := range []struct {
		name, protocol string
		cfg            TurnDetectionConfig
		want, mismatch string
		fatal          bool
	}{
		{"openai", openAI, TurnDetectionConfig{}, serverVAD, "", false},
		{"omni", DashScopeOmni, TurnDetectionConfig{}, omniVAD, "", false},
		{"token", TokenPlanAudio, TurnDetectionConfig{}, tokenVAD, "", false},
		{"custom", openAI, custom, `{"type":"server_vad","threshold":0,"prefix_padding_ms":0,"silence_duration_ms":1200,"create_response":false,"interrupt_response":false}`, "", false},
		{"semantic", openAI, TurnDetectionConfig{Type: "semantic_vad"}, semantic, "", false},
		{"omni-semantic", DashScopeOmni, TurnDetectionConfig{Type: "semantic_vad"}, strings.Replace(omniVAD, "server_vad", "semantic_vad", 1), "", false},
		{"token-smart", TokenPlanAudio, TurnDetectionConfig{Type: "smart_turn_v2"}, `{"type":"smart_turn_v2","threshold":0.6}`, "", false},
		{"ignore-threshold", openAI, TurnDetectionConfig{}, serverVAD, "threshold", false},
		{"ignore-silence", TokenPlanAudio, TurnDetectionConfig{}, tokenVAD, "silence_duration_ms", false},
		{"omit-padding", DashScopeOmni, TurnDetectionConfig{}, omniVAD, "prefix_padding_ms", false},
		{"omit-openai-create", openAI, TurnDetectionConfig{}, serverVAD, "create_response", true},
		{"enable-interrupt", openAI, TurnDetectionConfig{}, serverVAD, "interrupt_response", true},
		{"omit-create", DashScopeOmni, TurnDetectionConfig{}, omniVAD, "create_response", false},
		{"ignore-semantic", openAI, TurnDetectionConfig{Type: "semantic_vad"}, semantic, "eagerness", false},
		{"wrong-type", TokenPlanAudio, TurnDetectionConfig{}, tokenVAD, "type", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer ws.CloseNow()
				if tc.protocol != openAI {
					if writeFrame(ctx, ws, map[string]string{"type": "session.created"}) != nil {
						return
					}
				}
				_, raw, err := ws.Read(ctx)
				var request, want map[string]any
				if err != nil || json.Unmarshal(raw, &request) != nil || json.Unmarshal([]byte(tc.want), &want) != nil {
					t.Error("invalid setup")
					return
				}
				session := request["session"].(map[string]any)
				parent := session
				if tc.protocol == openAI {
					parent = session["audio"].(map[string]any)["input"].(map[string]any)
				}
				got, ok := parent["turn_detection"].(map[string]any)
				if !ok || !reflect.DeepEqual(got, want) {
					t.Errorf("sent %v, want %v", got, want)
					return
				}
				switch tc.mismatch {
				case "threshold":
					got[tc.mismatch] = 0.5
				case "silence_duration_ms":
					got[tc.mismatch] = 600
				case "interrupt_response":
					got[tc.mismatch] = true
				case "eagerness":
					got[tc.mismatch] = "auto"
				case "type":
					got[tc.mismatch] = "smart_turn"
				default:
					delete(got, tc.mismatch)
				}
				request["type"] = "session.updated"
				if writeFrame(ctx, ws, request) != nil {
					return
				}
				_, _, _ = ws.Read(ctx)
			}))
			defer server.Close()
			p, err := fixtureNewRealtimeProvider(RealtimeConfig{Protocol: tc.protocol, Model: "qwen3.8-omni-flash-realtime", URL: "ws" + strings.TrimPrefix(server.URL, "http"), TurnDetection: tc.cfg})
			if err != nil {
				t.Fatal(err)
			}
			if p.bargeIn != 500*time.Millisecond || p.transcriptWait != 3*time.Second {
				t.Fatal("default ASR wait", p.transcriptWait)
			}
			conn, _, err := p.open(ctx, contract.ModeVAD, "", "test", nil)
			if conn != nil {
				defer conn.CloseNow()
			}
			if (err != nil) != tc.fatal {
				t.Fatalf("acknowledgement %s: %v", tc.mismatch, err)
			}
		})
	}
}

func TestTurnDetectionRefreshLogsOnlyVerifiedSettings(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(old)
	p, err := fixtureNewRealtimeProvider(RealtimeConfig{Protocol: TokenPlanAudio, Model: TokenPlanCallModel, URL: "ws://127.0.0.1", APIKey: "private-key"})
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"server_vad", "private-kind"} {
		v, err := decodeProviderEvent([]byte(`{"type":"session.updated","session":{"instructions":"private-instructions","turn_detection":{"type":"` + kind + `","threshold":0.6,"silence_duration_ms":1100,"api_key":"private-field"}}}`))
		if err != nil || p.verifyUpdate(contract.ModeVAD, v.(detectionUpdate)) != (kind == "server_vad") {
			t.Fatal("unexpected refresh", err)
		}
	}
	if strings.Contains(out.String(), "private") || !strings.Contains(out.String(), "1100") || !strings.Contains(out.String(), "0.6") {
		t.Fatal(out.String())
	}
}
