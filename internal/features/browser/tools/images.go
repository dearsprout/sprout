package tools

import (
	"context"
	"encoding/json"

	browser "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
)

func (r *Tools) BrowserImageResult(ctx context.Context, work workdata.Work, result browser.Result, err error) (any, error) {
	if err != nil {
		return result, browserToolError(err)
	}
	if result.Run.Runtime == "device" {
		// Installation and opening URL belong to the phone. Only an
		// authorized page response may supply document data to the model.
		result.Run.DeviceID, result.Run.OpeningURL = "", ""
		result.Run.Title, result.Run.URL, result.Run.Tabs = "", "", nil
		if result.Run.DeviceLease != "active" {
			result.Page = nil
		}
		return result, nil
	}
	if result.Page == nil || result.Page.Screenshot == nil {
		return result, nil
	}
	var images []media.ModelImage
	if r.WorkspaceFiles == nil {
		result.Page.ScreenshotError = "snapshot_store_unavailable"
	} else {
		img := *result.Page.Screenshot
		img.Source = "browser"
		ref, saveErr := r.WorkspaceFiles.SaveModelImage(ctx, work.SessionID, img)
		if saveErr != nil {
			result.Page.ScreenshotError = "snapshot_store_unavailable"
		} else {
			images = []media.ModelImage{ref}
		}
	}
	// A cache failure does not turn a confirmed click into a retryable input failure.
	data, err := json.Marshal(struct {
		browser.Result
		Images   []string `json:"images,omitempty"`
		ResultID string   `json:"result_id,omitempty"`
	}{result, func() []string {
		ids := []string{}
		for _, img := range images {
			ids = append(ids, "i"+img.SHA256)
		}
		return ids
	}(), func() string {
		if len(images) > 0 {
			return "r" + images[0].SHA256
		}
		return ""
	}()})
	return assistantdata.ImageResult{Text: string(data), Images: images}, err
}
