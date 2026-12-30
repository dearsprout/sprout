package http

import browsercontract "github.com/dearsprout/sprout/internal/features/browser/api/window"

type browserResult struct {
	Run    browsercontract.Snapshot `json:"run"`
	Page   *browserPage             `json:"page,omitempty"`
	Notice string                   `json:"notice,omitempty"`
}

type browserPage struct {
	Loading         bool             `json:"loading,omitempty"`
	Details         map[string]any   `json:"element,omitempty"`
	ScreenshotError string           `json:"screenshotError,omitempty"`
	URL             string           `json:"url"`
	Title           string           `json:"title"`
	Text            string           `json:"text"`
	Elements        []browserElement `json:"elements"`
	Truncated       bool             `json:"truncated"`
}

type browserElement struct {
	Href     string `json:"href,omitempty"`
	ImageURL string `json:"imageUrl,omitempty"`
	Index    int    `json:"index,omitempty"`
	Ref      string `json:"ref"`
	Role     string `json:"role"`
	Name     string `json:"name"`
}

func browserResponse(result browsercontract.Result) browserResult {
	out := browserResult{Run: result.Run, Notice: result.Notice}
	if p := result.Page; p != nil {
		elements := make([]browserElement, len(p.Elements))
		for i, v := range p.Elements {
			elements[i] = browserElement(v)
		}
		out.Page = &browserPage{p.Loading, p.Details, p.ScreenshotError, p.URL, p.Title, p.Text, elements, p.Truncated}
	}
	return out
}
