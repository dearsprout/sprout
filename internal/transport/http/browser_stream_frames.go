package http

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"time"

	"github.com/coder/websocket"
	browsercontract "github.com/dearsprout/sprout/internal/features/browser/api/window"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func readBrowserStreamJSON(ctx context.Context, conn *websocket.Conn, value any) error {
	kind, payload, err := conn.Read(ctx)
	if err != nil {
		return err
	}
	if kind != websocket.MessageText {
		return recorderr.ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(payload))
	if err := d.Decode(value); err != nil {
		return err
	}
	var extra json.RawMessage
	if d.Decode(&extra) != io.EOF {
		return recorderr.ErrInvalid
	}
	return nil
}

func writeBrowserStreamJSON(ctx context.Context, conn *websocket.Conn, value any) error {
	body, err := json.Marshal(wireLists(value))
	if err != nil {
		return err
	}
	writeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return conn.Write(writeCtx, websocket.MessageText, body)
}

func validBrowserEditableRects(frame browsercontract.StreamFrame, editables []browsercontract.EditableRect) []browsercontract.EditableRect {
	if frame.Anchor == "" || len(editables) == 0 {
		return nil
	}
	result := make([]browsercontract.EditableRect, 0, min(len(editables), maxBrowserEditableRects))
	for _, rect := range editables[:min(len(editables), maxBrowserEditableRects)] {
		if rect.X < 0 || rect.Y < 0 || rect.X >= frame.Width || rect.Y >= frame.Height ||
			rect.Width <= 0 || rect.Width > frame.Width-rect.X ||
			rect.Height <= 0 || rect.Height > frame.Height-rect.Y {
			continue
		}
		switch rect.InputMode {
		case "text", "search", "email", "url", "tel", "numeric", "decimal":
			result = append(result, rect)
		}
	}
	return result
}

func writeBrowserFrame(ctx context.Context, conn *websocket.Conn, frame browsercontract.StreamFrame, control bool, editables []browsercontract.EditableRect) error {
	if !control || frame.Anchor == "" {
		editables = nil
	}
	header, err := json.Marshal(struct {
		Version     int                            `json:"version"`
		Sequence    uint64                         `json:"seq"`
		ID          string                         `json:"frameId"`
		TabID       string                         `json:"tabId"`
		Width       int                            `json:"width"`
		Height      int                            `json:"height"`
		Revision    int64                          `json:"revision"`
		Interactive bool                           `json:"interactive"`
		Editables   []browsercontract.EditableRect `json:"editables,omitempty"`
	}{1, frame.Sequence, frame.ID, frame.TabID, frame.Width, frame.Height, frame.Revision, control && frame.Anchor != "", editables})
	if err != nil {
		return err
	}
	packet := make([]byte, 4, 4+len(header)+len(frame.JPEG))
	binary.BigEndian.PutUint32(packet, uint32(len(header)))
	packet = append(packet, header...)
	packet = append(packet, frame.JPEG...)
	writeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return conn.Write(writeCtx, websocket.MessageBinary, packet)
}
