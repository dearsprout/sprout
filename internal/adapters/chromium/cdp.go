package chromium

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"
)

// Chromium's remote-debugging-pipe uses NUL-terminated JSON on descriptors
// 3 and 4. A single reader dispatches replies and ordered events even when no
// page action is running.
type protocol struct {
	in          *os.File
	out         *os.File
	reader      *bufio.Reader
	partial     []byte
	handleFrame func(frame) error

	writes     chan struct{}
	done       chan struct{}
	readerDone chan struct{}
	once       sync.Once
	mu         sync.Mutex
	nextID     int
	waiters    map[int]*pendingReply
	failure    error
	stopReason string
}

const (
	maxProtocolFrame  = 8 << 20
	cdpCommandTimeout = 12 * time.Second
	cdpWriteTimeout   = 2 * time.Second
	cdpFrameTimeout   = 15 * time.Second // idle time, not the whole frame
)

type pendingReply struct {
	frame chan frame
	limit int
}

type command struct {
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
	Session string `json:"sessionId,omitempty"`
}

type frame struct {
	oversized bool
	ID        int             `json:"id"`
	Method    string          `json:"method"`
	Session   string          `json:"sessionId"`
	Params    json.RawMessage `json:"params"`
	Result    json.RawMessage `json:"result"`
	Error     *struct {
		Code int `json:"code"`
	} `json:"error"`
}

type commandRejection struct {
	method string
	code   int
}

func (e *commandRejection) Error() string {
	return fmt.Sprintf("Chromium rejected %s (%d)", e.method, e.code)
}

func (e *commandRejection) Unwrap() error { return browsercontract.ErrUnavailable }

func (p *protocol) send(method, session string, params any) (int, error) {
	return p.write(context.Background(), method, session, params, nil)
}

func (p *protocol) start() {
	p.writes = make(chan struct{}, 1)
	p.done = make(chan struct{})
	p.readerDone = make(chan struct{})
	p.waiters = make(map[int]*pendingReply)
	go p.readLoop()
}

func (p *protocol) readLoop() {
	defer close(p.readerDone)
	for {
		item, err := p.read()
		if err != nil {
			reason := "read_error"
			var syntax *json.SyntaxError
			var shape *json.UnmarshalTypeError
			switch {
			case errors.Is(err, io.EOF):
				reason = "eof"
			case errors.Is(err, os.ErrDeadlineExceeded):
				reason = "frame_timeout"
			case errors.As(err, &syntax), errors.As(err, &shape):
				reason = "invalid_json"
			}
			p.stop(fmt.Errorf("%w: Chromium reply pipe", browsercontract.ErrUnavailable), reason)
			return
		}
		if item.ID != 0 {
			p.mu.Lock()
			reply := p.waiters[item.ID]
			delete(p.waiters, item.ID)
			p.mu.Unlock()
			if reply != nil {
				reply.frame <- item
				continue
			}
		}
		if !item.oversized && p.handleFrame != nil {
			if err := p.handleFrame(item); err != nil {
				p.stop(err, "handle_frame_"+browsercontract.ErrorCode(err))
				return
			}
		}
	}
}

func (p *protocol) stop(err error, reason string) {
	p.once.Do(func() {
		p.mu.Lock()
		p.failure = err
		p.stopReason = reason
		p.mu.Unlock()
		if p.done != nil {
			close(p.done)
		}
		if p.in != nil {
			_ = p.in.Close()
		}
		if p.out != nil {
			_ = p.out.Close()
		}
	})
}

func (p *protocol) err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.failure
}

func (p *protocol) write(ctx context.Context, method, session string, params any, reply *pendingReply) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, cdpWriteTimeout)
	defer cancel()
	select {
	case p.writes <- struct{}{}:
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-p.done:
		return 0, p.err()
	}
	defer func() { <-p.writes }()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	select {
	case <-p.done:
		return 0, p.err()
	default:
	}
	p.mu.Lock()
	p.nextID++
	id := p.nextID
	if reply != nil {
		p.waiters[id] = reply
	}
	p.mu.Unlock()
	data, err := json.Marshal(command{id, method, params, session})
	if err != nil {
		return id, err
	}
	deadline, _ := ctx.Deadline()
	if err := p.in.SetWriteDeadline(deadline); err != nil {
		err = fmt.Errorf("%w: Chromium write deadline", browsercontract.ErrUnavailable)
		p.stop(err, "write_deadline_error")
		return id, err
	}
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(cancelled)
		_ = p.in.SetWriteDeadline(time.Now())
	})
	defer func() {
		if !stop() {
			<-cancelled
		}
	}()
	if n, err := p.in.Write(append(data, 0)); err != nil {
		// A cancelled command that never reached Chrome cannot corrupt the
		// NUL-delimited stream. This is common with short focus samples.
		if n == 0 && errors.Is(err, os.ErrDeadlineExceeded) {
			if ctx.Err() != nil {
				return id, ctx.Err()
			}
			return id, context.DeadlineExceeded
		}
		// A partial command cannot be safely resumed.
		reason := "write_error"
		if n != 0 {
			reason = "partial_write"
		}
		err := fmt.Errorf("%w: Chromium write command %s", browsercontract.ErrUnavailable, method)
		p.stop(err, reason)
		return id, err
	}
	return id, nil
}

func (p *protocol) read() (frame, error) {
	// No deadline between messages. Once the first byte arrives, allow a
	// slow producer to keep making progress without extending any caller.
	if _, err := p.reader.Peek(1); err != nil {
		return frame{}, err
	}
	defer p.out.SetReadDeadline(time.Time{})
	p.partial = p.partial[:0]
	size, limit := 0, maxProtocolFrame
	for {
		if err := p.out.SetReadDeadline(time.Now().Add(cdpFrameTimeout)); err != nil {
			return frame{}, err
		}
		chunk, err := p.reader.ReadSlice(0)
		// Only the specific pending screenshot reply can use a larger
		// allowance. Unsolicited events keep the protocol's regular limit.
		if size <= maxProtocolFrame && size+len(chunk) > maxProtocolFrame {
			id := leadingReplyID(p.partial)
			p.mu.Lock()
			if reply := p.waiters[id]; reply != nil {
				limit = max(limit, reply.limit)
			}
			p.mu.Unlock()
		}
		size += len(chunk)
		if size <= limit {
			p.partial = append(p.partial, chunk...)
		}
		switch err {
		case nil:
			if size > limit {
				// Drain through the delimiter. Never dispatch a truncated event
				// (in particular, never resume a paused request or target).
				id := leadingReplyID(p.partial)
				slog.Warn("Chromium frame discarded", "reason", "frame_too_large", "bytes", size, "reply_id", id)
				return frame{ID: id, oversized: true}, nil
			}
			var result frame
			err = json.Unmarshal(p.partial[:len(p.partial)-1], &result)
			p.partial = p.partial[:0]
			return result, err
		case bufio.ErrBufferFull:
		default:
			return frame{}, err
		}
	}
}

// Chrome puts the command ID first in replies. If we can't identify it
// safely, the original caller still has its own deadline.
func leadingReplyID(prefix []byte) int {
	decoder := json.NewDecoder(bytes.NewReader(prefix[:min(len(prefix), 128)]))
	open, _ := decoder.Token()
	key, _ := decoder.Token()
	var id int
	if open == json.Delim('{') && key == "id" && decoder.Decode(&id) == nil {
		return id
	}
	return 0
}

func (p *protocol) call(ctx context.Context, method, session string, params, response any) error {
	return p.callWithLimit(ctx, method, session, params, response, maxProtocolFrame)
}

func (p *protocol) callWithLimit(ctx context.Context, method, session string, params, response any, limit int) (failure error) {
	started := time.Now()
	stage := "write"
	defer func() {
		if failure != nil {
			slog.WarnContext(ctx, "Chromium command failed", "method", method, "stage", stage, "session_id", session, "duration_ms", time.Since(started).Milliseconds(), "code", browsercontract.ErrorCode(failure), "timeout", errors.Is(failure, context.DeadlineExceeded), "cancelled", errors.Is(failure, context.Canceled))
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, cdpCommandTimeout)
	defer cancel()
	reply := make(chan frame, 1)
	id, err := p.write(ctx, method, session, params, &pendingReply{frame: reply, limit: limit})
	defer func() {
		p.mu.Lock()
		delete(p.waiters, id)
		p.mu.Unlock()
	}()
	if err != nil {
		return err
	}
	stage = "reply"
	select {
	case result := <-reply:
		if err := ctx.Err(); err != nil {
			return err
		}
		if result.oversized {
			return errors.New("Chromium reply exceeds frame limit")
		}
		if result.Error != nil {
			return &commandRejection{method: method, code: result.Error.Code}
		}
		if response != nil {
			return json.Unmarshal(result.Result, response)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-p.done:
		return p.err()
	}
}
