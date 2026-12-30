package resources

import (
	"context"
	"encoding/json"
	"fmt"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

// ResourceStore defines storage needed by the resources tool handlers.
type ResourceStore interface {
	SaveResource(context.Context, string, workdata.Resource) error
	Resources(context.Context, string, string) ([]workdata.Resource, error)
	DeleteResource(context.Context, string, string, string) error
}

func ResourceList[T any](ctx context.Context, store ResourceStore, session, kind string) ([]T, error) {
	rows, err := store.Resources(ctx, session, kind)
	if err != nil {
		return nil, err
	}
	found := make([]T, 0, len(rows))
	for _, row := range rows {
		var item T
		if err := json.Unmarshal(row.Data, &item); err != nil {
			return nil, fmt.Errorf("decode %s resource: %w", kind, err)
		}
		found = append(found, item)
	}
	return found, nil
}

func ResourceGet[T any](ctx context.Context, store ResourceStore, session, kind, id string) (T, error) {
	var item T
	rows, err := store.Resources(ctx, session, kind)
	if err != nil {
		return item, err
	}
	for _, row := range rows {
		if row.ID == id {
			if err := json.Unmarshal(row.Data, &item); err != nil {
				return item, fmt.Errorf("decode %s resource: %w", kind, err)
			}
			return item, nil
		}
	}
	return item, recorderr.ErrNotFound
}
