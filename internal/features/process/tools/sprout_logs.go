package tools

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"time"

	p "github.com/dearsprout/sprout/internal/features/process/contract"
	a "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type LogReader interface {
	Read(context.Context, p.LogQuery) (p.LogPage, error)
}

func (r *Tools) RegisterLogs(reader LogReader) {
	if reader == nil {
		return
	}
	const name = "sprout.read_logs"
	fields := []rttool.Field{
		{Name: "source", Kind: "string", Schema: map[string]any{"type": "string", "enum": []string{"daemon", "audit"}}},
		rttool.Optional("start"), rttool.Optional("end"), rttool.Optional("recent"), rttool.Optional("level"),
		{Name: "keyword", Kind: "string", Literal: true, MaxBytes: 512}, rttool.Optional("call_id"), rttool.Optional("work_id"), rttool.Optional("session_id"),
		{Name: "limit", Kind: "integer", Schema: map[string]any{"type": "integer", "minimum": 1, "maximum": 200}},
	}
	entry := a.MakeEntry(name, "tools/sprout-read-logs", tooldata.Use(tooldata.Serial, tooldata.Root, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 sprout.read_logs", tooldata.Generic, tooldata.NoActivity)), fields, func(ctx context.Context, _ a.Invocation, args rttool.Arguments) (any, error) {
		q := p.LogQuery{Source: args.Text("source"), Level: strings.ToUpper(args.Text("level")), Keyword: args.Text("keyword"), CallID: args.Text("call_id"), WorkID: args.Text("work_id"), SessionID: args.Text("session_id"), Limit: int(args.Integer("limit"))}
		if q.Source == "" {
			q.Source = "daemon"
		}
		if args["limit"] == nil {
			q.Limit = 50
		}
		if q.Source != "daemon" && q.Source != "audit" || q.Limit < 1 || q.Limit > 200 {
			return nil, rttool.InputError("来源为 daemon 或 audit，条数为 1 到 200。")
		}
		switch q.Level {
		case "", "INFO", "WARN", "ERROR", "DEBUG":
		default:
			return nil, rttool.InputError("日志级别无效。")
		}
		if args.Has("recent") && (args.Has("start") || args.Has("end")) {
			return nil, rttool.InputError(`时间参数冲突。查最近时段只传 {"recent":"30m"}，查指定时段请去掉 recent，传 {"start":"2026-01-01T10:00:00Z","end":"2026-01-01T10:30:00Z"}。`)
		}
		q.End = time.Now()
		for key, dst := range map[string]*time.Time{"start": &q.Start, "end": &q.End} {
			if value := args.Text(key); value != "" {
				at, err := time.Parse(time.RFC3339, value)
				if err != nil {
					return nil, rttool.InputError("起止时间请用带时区的 RFC3339 格式。")
				}
				*dst = at
			}
		}
		if recent := args.Text("recent"); recent != "" {
			delta, err := time.ParseDuration(recent)
			if err != nil || delta <= 0 {
				return nil, rttool.InputError("recent 请填正时长，如 30m 或 2h。")
			}
			q.Start = q.End.Add(-delta)
		}
		if q.Start.IsZero() {
			q.Start = q.End.Add(-30 * 24 * time.Hour)
		}
		if q.Start.After(q.End) {
			return nil, rttool.InputError("起始时间晚于结束时间。")
		}
		page, err := reader.Read(ctx, q)
		if q.Source == "daemon" && errors.Is(err, fs.ErrNotExist) {
			return nil, rttool.InputError("没有找到运行日志文件。")
		}
		if err != nil {
			return nil, rttool.InputError("该日志不可用或路径受保护。")
		}
		return page, nil
	})
	entry.Allowed = processControlWork
	r.Entries.Set(name, entry)
}
