package prompts

import "context"

func ValidateSnapshot(raw []byte) error { _, err := Decode(raw); return err }
func Restore(ctx context.Context, raw []byte) (context.Context, error) {
	snapshot, err := Decode(raw)
	if err != nil {
		return nil, err
	}
	return WithSnapshot(ctx, snapshot), nil
}
