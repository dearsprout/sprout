package browser

import (
	"context"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

func attachObservationImage(ctx context.Context, slot *window, page *contract.Page) {
	source, ok := slot.engine.(contract.ObservationImageEngine)
	if !ok {
		return
	}
	img, err := source.ObservationImage(ctx)
	if err != nil {
		page.ScreenshotError = contract.ErrorCode(err)
		return
	}
	page.Screenshot = &img
}
