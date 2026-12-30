package identity

import (
	"io"

	data "github.com/dearsprout/sprout/internal/features/identity/contract"
)

type MediaService interface {
	CandidateDigests(id string, file data.MotionFile) (video, still string)
	SaveMotion(id string, body []byte, video bool) (string, error)
	RemoveMotion(id string) error
	SaveImage(reader io.Reader) (path, stem string, err error)
	SavePreparedImage(img PreparedImage) (path, stem string, err error)
	OpenImage(path string) (MediaFile, string, error)
	OpenMedia(path string) (MediaFile, string, error)
	Preview(path string, size int) ([]byte, error)
}
