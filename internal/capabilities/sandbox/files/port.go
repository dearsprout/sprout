package files

import (
	"context"
	"github.com/dearsprout/sprout/internal/shared/media"
	"io"
	"io/fs"
)

type File interface {
	fs.File
	io.ReadSeeker
	io.ReaderAt
}
type Service interface {
	Paths() Paths
	Thumbnail(context.Context, File) ([]byte, error)
	Subscribe(q SubscribeRequest) (Subscription, error)
	Cursor() string
	EventChanges() <-chan struct{}
	Events(connID, after string) ([]Event, string, error)
	Watch(ctx context.Context)
	ReadForModel(ctx context.Context, session, p string, offset, limit int64) (string, error)
	ModelFileReceipt(q ModelFileRequest) (string, bool, error)
	ModifyForModel(ctx context.Context, q ModelFileRequest) (string, error)
	HasDocumentReader() bool
	ReadContentForModel(ctx context.Context, session, p string, offset, limit int64) (ModelRead, error)
	ResolveModelImage(ctx context.Context, session string, ref media.ModelImage) (media.ModelImage, error)
	SaveModelImage(ctx context.Context, session string, img media.ModelImage) (media.ModelImage, error)
	Close() error
	Stat(p string) (Entry, error)
	OpenFile(p string) (File, Entry, error)
	Read(q ReadRequest) (ReadResult, error)
	CreateFile(path string, data []byte) error
	Write(q WriteRequest) (WriteResult, error)
	Rename(source, destination string, parents, overwrite bool) error
	Delete(p string, recursive bool) error
	List(ctx context.Context, q Query) (Page, error)
	Upload(pipeline, id, destination string, data []byte) (UploadRecord, bool, error)
}
