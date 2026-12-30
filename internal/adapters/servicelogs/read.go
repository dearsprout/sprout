// Package servicelogs reads bounded snapshots of the two local log streams.
package servicelogs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	activity "github.com/dearsprout/sprout/internal/features/activity/contract"
	p "github.com/dearsprout/sprout/internal/features/process/contract"
	"github.com/dearsprout/sprout/internal/shared/redact"
	"golang.org/x/sys/unix"
)

const (
	maxRead   = 4 << 20
	maxReturn = 32 << 10
	maxRecord = 64 << 10
	chunk     = 32 << 10
)

type Reader struct{ Home, AuditDir string }

// Walk from the trusted root one component at a time. Never resolve a
// symlink, even during rotation. A FIFO must not block the tool on open.
func (r Reader) open(name string) (*os.File, error) {
	if !filepath.IsLocal(name) {
		return nil, os.ErrInvalid
	}
	fd, err := unix.Open(r.Home, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(name, "/")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			unix.Close(fd)
			return nil, os.ErrInvalid
		}
		flags := unix.O_NOFOLLOW | unix.O_RDONLY | unix.O_NONBLOCK | unix.O_CLOEXEC
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		}
		next, err := unix.Openat(fd, part, flags, 0)
		unix.Close(fd)
		if err != nil {
			return nil, err
		}
		fd = next
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		unix.Close(fd)
		return nil, os.ErrPermission
	}
	return os.NewFile(uintptr(fd), name), nil
}

func (r Reader) Read(ctx context.Context, q p.LogQuery) (p.LogPage, error) {
	page := p.LogPage{Source: q.Source, Records: []p.LogRecord{}}
	if q.Limit < 1 || q.Limit > 200 || q.Source != "daemon" && q.Source != "audit" {
		return page, os.ErrInvalid
	}
	end := q.End
	if end.IsZero() {
		end = time.Now()
	}
	page.Start, page.End = q.Start, end
	budget, remaining := maxRead, maxReturn-384
	day := end.UTC()
	stopped := false
	for i := 0; i < 31; i++ {
		if err := ctx.Err(); err != nil {
			return page, err
		}
		name := "daemon.log"
		if q.Source == "audit" {
			if day.Format(time.DateOnly) < q.Start.UTC().Format(time.DateOnly) {
				break
			}
			name = filepath.Join(r.AuditDir, "audit-"+day.Format(time.DateOnly)+".jsonl")
			day = day.AddDate(0, 0, -1)
		}
		f, err := r.open(name)
		if errors.Is(err, os.ErrNotExist) && q.Source == "audit" {
			continue
		}
		if err != nil {
			return page, err
		}
		exhausted, err := reverse(ctx, f, &budget, q.Source, func(record string) bool {
			entry, ids, ok := parse(record, q.Source)
			if !ok {
				page.ScanIncomplete = true
				return true
			}
			if entry.Time.After(end) || entry.Time.Before(q.Start) || q.Level != "" && entry.Level != q.Level {
				return true
			}
			if q.CallID != "" && q.CallID != ids["call_id"] || q.WorkID != "" && q.WorkID != ids["work_id"] || q.SessionID != "" && q.SessionID != ids["session_id"] {
				return true
			}
			entry.Text = redact.Log(activity.Safe(entry.Text, maxRecord))
			if !strings.Contains(entry.Text, q.Keyword) {
				return true
			}
			if len(page.Records) >= q.Limit {
				stopped = true
				return false
			}
			raw, _ := json.Marshal(entry)
			if len(raw)+1 > remaining {
				if len(page.Records) > 0 {
					stopped = true
					return false
				}
				// Clip only after masking. Bound encoded tool bytes, not rune count.
				for len(raw)+1 > remaining {
					entry.Text = activity.Clip(entry.Text, len([]rune(entry.Text))/2)
					raw, _ = json.Marshal(entry)
				}
				page.Truncated = true
			}
			remaining -= len(raw) + 1
			page.Records = append(page.Records, entry)
			return true
		})
		f.Close()
		if err != nil {
			return page, err
		}
		if stopped {
			page.Truncated = true
			break
		}
		if !exhausted {
			page.ScanIncomplete = true
		}
		if budget == 0 || q.Source == "daemon" {
			break
		}
	}
	if !stopped && q.Source == "audit" && day.Format(time.DateOnly) >= q.Start.UTC().Format(time.DateOnly) {
		page.ScanIncomplete = true
	}
	if len(page.Records) == 0 {
		page.Message = "在 " + page.Start.Format(time.RFC3339Nano) + " 至 " + page.End.Format(time.RFC3339Nano) + " 已扫描的日志中没有匹配记录。"
		if page.ScanIncomplete {
			page.Message += "部分日志未扫描或记录不完整。"
		}
	}
	slices.Reverse(page.Records)
	slices.SortStableFunc(page.Records, func(a, b p.LogRecord) int { return a.Time.Compare(b.Time) })
	return page, nil
}

var header = regexp.MustCompile(`^(?:\d{4}[/-]\d\d[/-]\d\d[ T]\d\d:\d\d:\d\d(?:\.\d+)? |time=\S+ )`)
var fields = regexp.MustCompile(`(?:^| )(call_id|work_id|session_id)="?([^\s"]+)"?`)

// ReadAt freezes the upper offset. A partially written last line and an
// incomplete prefix at the byte budget are never projected as records.
func reverse(ctx context.Context, f *os.File, budget *int, source string, visit func(string) bool) (bool, error) {
	st, err := f.Stat()
	if err != nil {
		return false, err
	}
	pos := st.Size()
	var carry []byte
	var stack []string
	total := 0
	partial := true
	complete := true
	oversize := false
	buf := make([]byte, chunk)
	for pos > 0 && *budget > 0 {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		n := min(chunk, *budget, int(pos))
		pos -= int64(n)
		*budget -= n
		if _, err = f.ReadAt(buf[:n], pos); err != nil {
			if err == io.EOF {
				return false, nil
			}
			return false, err
		}
		data := append(bytes.Clone(buf[:n]), carry...)
		for {
			i := bytes.LastIndexByte(data, '\n')
			if i < 0 && pos > 0 {
				break
			}
			line := data[i+1:]
			if partial {
				partial = false
				if len(line) > 0 {
					complete = false
				}
			} else if len(line) > 0 {
				total += len(line) + 1
				if total > maxRecord {
					oversize = true
					complete = false
				}
				if !oversize {
					stack = append(stack, string(line))
				}
				if source == "audit" || header.Match(line) {
					if !oversize {
						slices.Reverse(stack)
						if !visit(strings.Join(stack, "\n")) {
							return false, nil
						}
					}
					stack = nil
					total = 0
					oversize = false
				}
			}
			if i < 0 {
				return complete && len(stack) == 0, nil
			}
			data = data[:i]
		}
		if len(data) > maxRecord {
			// Keep only the leading end of the next chunk to detect the record
			// boundary. No fragment of this overlong line will be returned.
			data = nil
			oversize = true
			complete = false
		}
		carry = data
	}
	return pos == 0 && complete, nil
}

func parse(raw, source string) (entry p.LogRecord, ids map[string]string, ok bool) {
	ids = map[string]string{}
	if source == "audit" {
		var row map[string]any
		if json.Unmarshal([]byte(raw), &row) != nil {
			return
		}
		stamp, _ := row["time"].(string)
		entry.Time, _ = time.Parse(time.RFC3339Nano, stamp)
		entry.Level, _ = row["level"].(string)
		for _, k := range []string{"call_id", "work_id", "session_id"} {
			ids[k], _ = row[k].(string)
		}
		delete(row, "time")
		delete(row, "level")

		data, _ := json.Marshal(row)
		entry.Text = string(data)
	} else {
		prefix := header.FindString(raw)
		if prefix == "" {
			return
		}
		stamp := strings.TrimSpace(prefix)
		if strings.HasPrefix(stamp, "time=") {
			entry.Time, _ = time.Parse(time.RFC3339Nano, stamp[5:])
		} else {
			stamp = strings.NewReplacer("/", "-", "T", " ").Replace(stamp)
			entry.Time, _ = time.ParseInLocation("2006-01-02 15:04:05", stamp, time.Local)
		}
		text := raw[len(prefix):]
		level, body, _ := strings.Cut(text, " ")
		entry.Level = strings.TrimPrefix(level, "level=")
		switch entry.Level {
		case "INFO", "WARN", "ERROR", "DEBUG":
			entry.Text = body
		default:
			entry.Level = "INFO"
			entry.Text = text
		}
		first, _, _ := strings.Cut(text, "\n")
		for _, m := range fields.FindAllStringSubmatch(first, -1) {
			ids[m[1]] = m[2]
		}
	}
	entry.Time = entry.Time.Local()
	return entry, ids, !entry.Time.IsZero()
}
