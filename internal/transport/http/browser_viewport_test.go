package http

import (
	"encoding/json"
	"testing"
)

func TestViewportRequest(t *testing.T) {
	var request struct {
		Viewport streamViewport `json:"viewport,omitzero"`
	}
	if err := json.Unmarshal([]byte(`{}`), &request); err != nil || request.Viewport.requested() != nil {
		t.Fatalf("omitted: %v, %+v", err, request)
	}
	for _, value := range []string{
		`null`, `{}`, `{"width":360}`, `{"height":640}`, `{"width":360,"height":-1}`,
		`{"width":360,"height":null}`, `{"width":-1,"height":640}`, `{"width":360.0,"height":640}`,
		`{"width":"360","height":640}`, `{"width":1e3,"height":640}`,
	} {
		if err := json.Unmarshal([]byte(`{"viewport":`+value+`}`), &request); err == nil {
			t.Errorf("accepted %s", value)
		}
	}
	for _, tc := range []struct {
		value         string
		width, height int
	}{
		{`{"width":393,"height":713,"extra":1}`, 393, 713},
		{`{"width":0,"height":999999999999999999999999}`, 320, 1200},
		{`{"width":1441,"height":319}`, 1440, 320},
	} {
		if err := json.Unmarshal([]byte(`{"viewport":`+tc.value+`}`), &request); err != nil {
			t.Fatal(err)
		}
		if size := request.Viewport.requested().Clamped(); size.Width != tc.width || size.Height != tc.height {
			t.Errorf("%s: %+v", tc.value, size)
		}
	}
}
