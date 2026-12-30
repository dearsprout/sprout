package contract

import "context"

type Operations struct {
	Validate func([]byte) error
	Restore  func(context.Context, []byte) (context.Context, error)
	Resolve  func(context.Context, string) string
}
