package sqlitetest

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"sync/atomic"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type BrowserFixture struct {
	address string
	Refs    int
	current string
	Closed  atomic.Bool
}

func (f *BrowserFixture) Launch(context.Context) (browsercontract.Engine, error) { return f, nil }

func (f *BrowserFixture) Navigate(ctx context.Context, address string) (browsercontract.Page, error) {
	f.address = address
	return f.Inspect(ctx)
}

func (f *BrowserFixture) Inspect(_ context.Context) (browsercontract.Page, error) {
	f.Refs++
	f.current = recorderr.NewID()
	return browsercontract.Page{URL: f.address, Title: "Fixture", Text: "body",
		Elements: []browsercontract.Element{{Ref: f.current, Role: "button", Name: "Next"}}}, nil
}

func (f *BrowserFixture) Click(ctx context.Context, ref string) (browsercontract.Page, error) {
	if ref == "" || ref != f.current {
		return browsercontract.Page{}, browsercontract.ErrStale
	}
	return f.Inspect(ctx)
}

func (f *BrowserFixture) Type(ctx context.Context, ref, _ string) (browsercontract.Page, error) {
	return f.Click(ctx, ref)
}

func (f *BrowserFixture) Screenshot(context.Context) ([]byte, error) {
	var out bytes.Buffer
	err := png.Encode(&out, image.NewGray(image.Rect(0, 0, 2, 2)))
	return out.Bytes(), err
}

func (f *BrowserFixture) ResetReferences() { f.current = "" }

func (f *BrowserFixture) Close() { f.Closed.Store(true) }

func (f *BrowserFixture) CurrentURL(context.Context) (string, error) { return f.address, nil }

func (f *BrowserFixture) SetApprovedOrigin(context.Context, string) error { return nil }
