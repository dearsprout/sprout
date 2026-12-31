package editorial

import (
	"context"
	"errors"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"slices"
	"testing"
)

type imageRecorder struct{ Store }

func (imageRecorder) SaveFeedImage(_ context.Context, _ workdata.Work, image publicweb.Image) (string, error) {
	return string(image.Data), nil
}

func TestOnlyObservedPicturesSurviveDownload(t *testing.T) {
	const root = "https://example.org/"
	a, b, c := root+"1.jpg", root+"2.jpg", root+"3.jpg"
	var calls []string
	s := Service{Store: imageRecorder{}, FeedImageReader: func(_ context.Context, url string) (publicweb.Image, error) {
		calls = append(calls, url)
		if url == b {
			return publicweb.Image{}, errors.New("unavailable")
		}
		return publicweb.Image{Data: []byte(url)}, nil
	}}
	draft := feeddata.Draft{Editorial: feeddata.Editorial{Sources: []feeddata.Source{{URL: root}}}}
	cover, extra := s.covers(t.Context(), workdata.Work{}, FeedUnit{Media: []string{root + "unknown.jpg", b, c, c, a}}, material{Images: []string{a, b, c}}, draft)
	if cover != c || !slices.Equal(extra, []string{a}) || !slices.Equal(calls, []string{b, c, a}) {
		t.Fatal(cover, extra, calls)
	}
}
