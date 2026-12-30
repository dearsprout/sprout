package model

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/media"
	"image"
	"image/png"
	"strings"
	"testing"
)

func independentImage(t *testing.T) *llm.Image {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	img, _, err := media.PrepareModelImage(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return &llm.Image{MediaType: img.MediaType, SHA256: img.SHA256, Width: img.Width, Height: img.Height, Data: img.Data}
}

func TestIndependentImageWireBatchAndBytes(t *testing.T) {
	img := independentImage(t)
	req := llm.Request{System: "fixture", Messages: []llm.Message{
		llm.Assistant("", llm.ToolCall{ID: "a", Name: "file.read", Arguments: `{"path":"a.png"}`}, llm.ToolCall{ID: "b", Name: "file.read", Arguments: `{"path":"b.txt"}`}, llm.ToolCall{ID: "c", Name: "file.read", Arguments: `{"path":"c.png"}`}),
		llm.Result("a", false, llm.Part{Type: "text", Text: "image a"}, llm.Part{Type: "image", Image: img}),
		llm.Result("b", false, llm.Part{Type: "text", Text: "text b"}),
		llm.Result("c", false, llm.Part{Type: "text", Text: "image c"}, llm.Part{Type: "image", Image: img}),
		llm.Text("assistant", "done"),
	}}
	raw, _ := json.Marshal(Config{}.chatRequest(req, "fixture"))
	var chat struct {
		Messages []struct {
			Role    string
			Content json.RawMessage
			CallID  string `json:"tool_call_id"`
		}
	}
	if err := json.Unmarshal(raw, &chat); err != nil {
		t.Fatal(err)
	}
	want := []string{"system", "assistant", "tool", "tool", "tool", "user", "assistant"}
	if len(chat.Messages) != len(want) {
		t.Fatal(string(raw))
	}
	for i, role := range want {
		if chat.Messages[i].Role != role {
			t.Fatal(string(raw))
		}
	}
	content := string(chat.Messages[5].Content)
	if !strings.Contains(content, "tool call a") || !strings.Contains(content, "tool call c") || strings.Count(content, base64.StdEncoding.EncodeToString(img.Data)) != 2 {
		t.Fatal(content)
	}
	raw, _ = json.Marshal(responsesRequest(req, "fixture"))
	var response struct {
		Input []struct {
			Type   string
			CallID string `json:"call_id"`
			Output json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		t.Fatal(err)
	}
	for _, index := range []int{3, 5} {
		if response.Input[index].Type != "function_call_output" || !strings.Contains(string(response.Input[index].Output), `"type":"input_image"`) || !strings.Contains(string(response.Input[index].Output), base64.StdEncoding.EncodeToString(img.Data)) {
			t.Fatal(string(raw))
		}
	}
	if string(response.Input[4].Output) != `"text b"` {
		t.Fatal(string(raw))
	}
}

func TestIndependentImageContextRejectsMetadataOnlyAndLimits(t *testing.T) {
	img := independentImage(t)
	if err := validateModelImages([]llm.Message{llm.Result("a", false, llm.Part{Type: "image", Image: img})}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"metadata", "wrong-role", "no-call", "wrong-mime", "too-many"} {
		t.Run(name, func(t *testing.T) {
			copy := *img
			m := llm.Result("a", false, llm.Part{Type: "image", Image: &copy})
			tres := m.Parts[0].ToolResult
			switch name {
			case "metadata":
				copy.Data = nil
			case "wrong-role":
				m.Role = "user"
			case "no-call":
				tres.CallID = ""
			case "wrong-mime":
				copy.MediaType = "image/jpeg"
			case "too-many":
				for len(tres.Content) < media.MaxContextImages+1 {
					tres.Content = append(tres.Content, llm.Part{Type: "image", Image: img})
				}
			}
			if err := validateModelImages([]llm.Message{m}); err == nil {
				t.Fatal("accepted invalid image context")
			}
		})
	}
}

func TestUploadedImageStaysWithItsUserMessage(t *testing.T) {
	img := independentImage(t)

	req := llm.Request{Messages: []llm.Message{
		{Role: "user", Parts: []llm.Part{{Type: "text", Text: "What is shown?"}, {Type: "image", Image: img}}},
	}}
	if err := validateModelImages(req.Messages); err != nil {
		t.Fatal(err)
	}
	for _, wire := range []struct {
		body     map[string]any
		key      string
		partType string
	}{
		{Config{}.chatRequest(req, "fixture"), "messages", "image_url"},
		{responsesRequest(req, "fixture"), "input", "input_image"},
	} {
		messages := wire.body[wire.key].([]any)
		last := messages[len(messages)-1].(map[string]any)
		content, _ := json.Marshal(last["content"])
		if last["role"] != "user" || !bytes.Contains(content, []byte("What is shown?")) ||
			!bytes.Contains(content, []byte(`"type":"`+wire.partType+`"`)) ||
			!bytes.Contains(content, []byte(modelImageURL(img))) {
			t.Fatalf("multipart user input missing: %s", content)
		}
	}
}
