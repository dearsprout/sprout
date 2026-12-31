package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/capabilities/sandbox/quickjs"
	"io/fs"
	"strings"
	"sync"
	"time"
)

// The guest has no host imports. Replay only the pure JS body with a growing
// journal of answers. Calls are serviced once against a private working set.
const driver = `(async(code,journal)=>{
 let i=0, pending=[];
 function invoke(op,args){
   const request=JSON.stringify({op,args}),index=i++;
   if(index>=64) throw Error("tool budget exceeded");
   if(index<journal.length){
     if(journal[index].request!==request)throw Error("non-deterministic tool sequence");
     const answer=journal[index].answer;
     if(op==="read" && args.required===true && answer.exists===false)
       return Promise.reject(Error(answer.message+": "+answer.path));
     return Promise.resolve(answer);
   }
   pending.push(request);
   return Promise.reject(Error("await file operation"));
 }
 const file=Object.fromEntries(["read","edit","write","apply_patch"].map(k=>[k,a=>invoke(k,a)]));
 let value,error;
 try{
 const AsyncFunction=(async()=>{}).constructor;
 value=await new AsyncFunction("tools",'"use strict";\n'+code)({file});
 }catch(e){error=String(e)}
 if(pending.length)return JSON.stringify({pending});
 if(i!==journal.length)error="inconsistent replay";
 return JSON.stringify({value,error,done:true})
})`

type answer struct {
	Request string `json:"request"`
	Answer  any    `json:"answer"`
}

var slots = make(chan struct{}, 2)

func (b *Batch) program(ctx context.Context) (json.RawMessage, error) {
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	w, err := quickjs.Compile()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	code, _ := json.Marshal(b.Request.Content)
	journal := []answer{}
	for round := 0; round <= 64; round++ {
		data, _ := json.Marshal(journal)
		if len(data) > 3<<20 {
			return nil, ErrTooLarge
		}
		raw, err := w.Eval(ctx, driver+"("+string(code)+","+string(data)+")", 0, 2<<20, nil)
		if err != nil {
			return nil, err
		}
		var out struct {
			Pending []string
			Error   string
			Value   json.RawMessage
			Done    bool
		}
		if json.Unmarshal(raw, &out) != nil {
			return nil, ErrInvalid
		}
		if out.Error != "" {
			return nil, errors.New(out.Error)
		}
		if len(out.Pending) == 0 {
			if !out.Done || len(out.Value) > 32<<10 {
				return nil, errors.New("return a compact summary (32 KiB maximum)")
			}
			return out.Value, nil
		}
		if len(journal)+len(out.Pending) > MaxBatch {
			return nil, ErrTooLarge
		}
		if err := b.prefetch(ctx, out.Pending); err != nil {
			return nil, err
		}
		total := len(data)
		for _, req := range out.Pending {
			v, err := b.invoke(ctx, req)
			if err != nil {
				return nil, fmt.Errorf("call %d: %w", len(journal)+1, err)
			}
			encoded, err := json.Marshal(answer{req, v})
			if err != nil {
				return nil, err
			}
			total += len(encoded)
			if total > 3<<20 {
				return nil, ErrTooLarge
			}
			journal = append(journal, answer{req, v})
		}
	}
	return nil, ErrTooLarge
}
func (b *Batch) invoke(ctx context.Context, raw string) (any, error) {
	var req struct {
		Op   string
		Args struct {
			Path, Patch   string
			Content       *string
			Old           *string `json:"old_text"`
			New           *string `json:"new_text"`
			OldAlias      *string `json:"old_string"`
			NewAlias      *string `json:"new_string"`
			All           bool    `json:"replace_all"`
			Start         int64   `json:"start_line"`
			End           int64   `json:"end_line"`
			Offset, Limit int64
			Required      bool `json:"required"`
		}
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return nil, err
	}
	a := req.Args
	if a.Required && req.Op != "read" {
		return nil, ErrInvalid
	}
	if req.Op == "apply_patch" {
		return true, b.Patch(ctx, a.Patch)
	}
	if req.Op == "read" && (a.Offset < 0 || a.Limit < 0) {
		return nil, ErrInvalid
	}
	d, err := b.document(ctx, a.Path, req.Op)
	if req.Op == "read" && (errors.Is(err, fs.ErrNotExist) || err == nil && !d.Exists && !d.Dirty) {
		b.missing = append(b.missing, a.Path)
		return map[string]any{"path": a.Path, "exists": false, "text": "", "message": "文件或目录不存在"}, nil
	}
	if err != nil {
		return nil, err
	}
	switch req.Op {
	case "read":
		text := d.Text
		if a.Offset != 0 || a.Limit != 0 {
			if a.Limit == 0 {
				a.Limit = 2000
			}
			text, err = ModelLines([]byte(text), max(a.Offset, 1), a.Limit)
			if err != nil {
				return nil, err
			}
		}
		return map[string]any{"path": a.Path, "text": text, "exists": true}, nil
	case "write":
		if a.Content == nil {
			return nil, ErrInvalid
		}
		d.Text = *a.Content
	case "edit":
		if !d.Exists && !d.Dirty {
			return nil, fs.ErrNotExist
		}
		if a.Old == nil {
			a.Old = a.OldAlias
		} else if a.OldAlias != nil {
			return nil, ErrInvalid
		}
		if a.New == nil {
			a.New = a.NewAlias
		} else if a.NewAlias != nil {
			return nil, ErrInvalid
		}
		if a.Old == nil || a.New == nil {
			return nil, ErrInvalid
		}
		out, _, err := ReplaceText([]byte(d.Text), ModelFileRequest{OldText: *a.Old, NewText: *a.New, ReplaceAll: a.All, StartLine: a.Start, EndLine: a.End})
		if err != nil {
			return nil, err
		}
		d.Text = string(out)
	default:
		return nil, ErrForbidden
	}
	if len(d.Text) > 1<<20 {
		return nil, ErrTooLarge
	}
	d.Dirty = true
	return true, nil
}

func (b *Batch) Run(ctx context.Context) (string, error) {
	if result, found, err := b.Service.ModelFileReceipt(b.Request); found || err != nil {
		return result, err
	}
	var value json.RawMessage
	var err error
	switch b.Request.Mode {
	case "file.apply_patch":
		err = b.Patch(ctx, b.Request.Content)
	case "tool.exec":
		value, err = b.program(ctx)
	default:
		return "", ErrInvalid
	}
	if err != nil {
		return "", err
	}
	receipt := map[string]any{"operations": b.Trace, "result": value}
	if len(b.missing) > 0 {
		receipt["missing"] = b.missing
	}
	result, err := json.Marshal(receipt)
	if err != nil || len(result) > 64<<10 {
		return "", ErrTooLarge
	}
	store, ok := b.Service.(BatchStore)
	if !ok {
		return "", ErrUnsupported
	}
	if err := store.CommitText(ctx, b.Request, b.Docs, string(result)); err != nil {
		return "", err
	}
	return string(result), nil
}

// Fetch independent reads in bounded groups. Merge in submission order;
// mutations and repeated reads see the same staged document.
func (b *Batch) prefetch(ctx context.Context, requests []string) error {
	if len(requests) < 2 {
		return nil
	}
	var paths []string
	seen := map[string]bool{}
	for _, raw := range requests {
		var req struct {
			Op   string
			Args struct{ Path string }
		}
		if json.Unmarshal([]byte(raw), &req) != nil || req.Op != "read" {
			break
		}
		p := req.Args.Path
		if b.Resolve != nil {
			var err error
			p, err = b.Resolve(p)
			if err != nil {
				return err
			}
			if !b.Allow(p, "read") {
				continue
			}
		}
		if !seen[p] && b.Docs[p] == nil {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	if len(paths) < 2 {
		return nil
	}
	if b.Docs == nil {
		b.Docs = map[string]*Document{}
	}
	for len(paths) > 0 {
		group := paths[:min(4, len(paths))]
		paths = paths[len(group):]
		docs := make([]*Document, len(group))
		errs := make([]error, len(group))
		var wg sync.WaitGroup
		for i, p := range group {
			wg.Go(func() {
				child := Batch{Service: b.Service, Request: b.Request, Allow: b.Allow}
				docs[i], errs[i] = child.document(ctx, p, "read")
			})
		}
		wg.Wait()
		for i, p := range group {
			if errs[i] != nil {
				return errs[i]
			}
			b.size += len(docs[i].Text)
			if b.size > 2<<20 {
				return ErrTooLarge
			}
			b.Docs[p] = docs[i]
		}
	}
	return nil
}
