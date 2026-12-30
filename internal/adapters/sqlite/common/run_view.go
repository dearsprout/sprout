package common

import (
	"context"
	"encoding/json"
	"fmt"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"slices"
)

type WorkCursor struct {
	Version          int   `json:"version"`
	ItemSeq          int64 `json:"itemSeq,omitempty"`
	WorkInputSeq     int64 `json:"workInputSeq,omitempty"`
	ProcessResultSeq int64 `json:"processResultSeq,omitempty"`
}

type fields = map[string]json.RawMessage

func ReadResume(ctx context.Context, db RunReader, id string) (*workdata.Resume, error) {
	rows, err := db.QueryContext(ctx, "SELECT domain,payload_json FROM work_records WHERE work_id=? AND domain IN ('observation','ideas','feed','join')", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	view := &workdata.Resume{Records: map[string]json.RawMessage{}}
	for rows.Next() {
		var name string
		var raw []byte
		if err := rows.Scan(&name, &raw); err != nil {
			return nil, err
		}
		view.Records[name] = raw
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	cp, items, found, err := LoadRun(ctx, db, id)
	if err != nil {
		return nil, err
	}
	if found {
		view.Cursor = cp
		view.Items = agent.View(items)
		if cp.FinalSeq > 0 && !slices.ContainsFunc(view.Items, func(it agent.Item) bool { return it.Seq == cp.FinalSeq }) {
			return nil, fmt.Errorf("run %s: no final at %d", id, cp.FinalSeq)
		}
	}
	return view, nil
}
