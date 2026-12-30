// Command generate-api extracts the successful HTTP and event payloads from
// the same expressions that decode or write them on the server.
package main

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dearsprout/sprout/scripts/apischema"
)

type payload struct {
	typ     types.Type
	present bool // a literal, an address, or a call that normalizes nil
}
type operation struct {
	query []string

	multipart                bool
	path                     string
	request, response, event []payload
}
type reader struct {
	*apischema.Source
	closures map[types.Object]ast.Expr
}
type scan struct {
	*reader
	operation
	seen map[ast.Node]bool
	op   string
}

func discover(s *apischema.Source) []operation {
	r := &reader{s, map[types.Object]ast.Expr{}}
	for _, file := range s.Files {
		ast.Inspect(file, func(n ast.Node) bool {
			if v, ok := n.(*ast.ValueSpec); ok && len(v.Names) == 1 && len(v.Values) == 1 {
				if _, ok := s.Info.TypeOf(v.Values[0]).Underlying().(*types.Signature); ok {
					r.closures[s.Object(v.Names[0])] = v.Values[0]
				}
			}
			if a, ok := n.(*ast.AssignStmt); ok && len(a.Lhs) == 1 && len(a.Rhs) == 1 && s.Info.TypeOf(a.Rhs[0]) != nil {
				if _, ok := s.Info.TypeOf(a.Rhs[0]).Underlying().(*types.Signature); ok {
					r.closures[s.Object(a.Lhs[0])] = a.Rhs[0]
				}
			}
			return true
		})
	}
	var out []operation
	for _, path := range s.Paths() {
		q := scan{reader: r, operation: operation{path: path}, seen: map[ast.Node]bool{}}
		q.op, _ = strings.CutPrefix(path, "POST /api/v1/fs/")
		h := s.Routes[path]
		q.follow(h)
		q.walk(h)
		out = append(out, q.operation)
	}
	return out
}

func (q *scan) follow(fn ast.Expr) {
	obj := q.Object(fn)
	if f := q.Functions[obj]; f != nil {
		q.walk(f.Body)
	}
	if f := q.closures[obj]; f != nil {
		q.walk(f)
	}
}

func (q *scan) value(e ast.Expr) payload {
	t := q.Info.TypeOf(e)
	if tuple, ok := t.(*types.Tuple); ok {
		t = tuple.At(0).Type()
	}
	p := payload{typ: t}
	switch v := e.(type) {
	case *ast.UnaryExpr:
		if v.Op == token.AND {
			return q.value(v.X)
		}
	case *ast.CallExpr:
		if obj := q.Object(v.Fun); obj != nil {
			p.present = obj.Name() == "nonnil" || obj.Name() == "make"
		}
	case *ast.CompositeLit:
		p.present = true
		if _, ok := t.Underlying().(*types.Map); ok && len(v.Elts) > 0 {
			// A literal response with fixed keys is a record, not an open dictionary.
			var fields []*types.Var
			var tags []string
			for i, e := range v.Elts {
				pair := e.(*ast.KeyValueExpr)
				key := q.String(pair.Key)
				if key == "" {
					return p
				}
				field := q.value(pair.Value)
				fields = append(fields, types.NewField(pair.Pos(), nil, fmt.Sprintf("Field%d", i), field.typ, false))
				tags = append(tags, fmt.Sprintf("json:%q", key))
			}
			p.typ = types.NewStruct(fields, tags)
		}
	}
	return p
}
func (q *scan) walk(root ast.Node) {
	if root == nil || q.seen[root] {
		return
	}
	q.seen[root] = true
	ast.Inspect(root, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.SwitchStmt:
			value := ""
			switch tag := n.Tag.(type) {
			case *ast.SelectorExpr:
				if tag.Sel.Name == "Pattern" {
					value = q.path
				}
			case *ast.Ident:
				if tag.Name == "op" && strings.HasPrefix(q.path, "POST /api/v1/fs/") {
					value = q.op
				}
			}
			if value != "" {
				for _, stmt := range n.Body.List {
					branch := stmt.(*ast.CaseClause)
					for _, v := range branch.List {
						if q.String(v) == value {
							q.walk(branch)
						}
					}
				}
				return false
			}
		case *ast.IfStmt:
			if cond, ok := n.Cond.(*ast.BinaryExpr); ok && cond.Op == token.EQL {
				if id, ok := cond.X.(*ast.Ident); ok && id.Name == "op" && q.String(cond.Y) != "" {
					if q.String(cond.Y) == q.op {
						q.walk(n.Body)
					} else {
						q.walk(n.Else)
					}
					return false
				}
			}
		case *ast.AssignStmt:
			if len(n.Rhs) == 1 {
				if id, ok := n.Lhs[0].(*ast.Ident); ok && ((id.Name == "result" && strings.HasPrefix(q.path, "POST /api/v1/fs/")) || (id.Name == "response" && strings.Contains(q.path, "/widgets/{widget}"))) {
					q.response = append(q.response, q.value(n.Rhs[0]))
				}
			}
		case *ast.IndexExpr:
			q.parameter(n.X, n.Index)
		case *ast.CallExpr:
			return q.call(n)
		}
		return true
	})
}

func (q *scan) call(c *ast.CallExpr) bool {
	obj := q.Object(c.Fun)
	if obj == nil {
		return true
	}
	name := obj.Name()
	args := c.Args
	file := filepath.Base(q.Set.Position(c.Pos()).Filename)
	switch name {
	case "Get", "Has":
		if sel, ok := c.Fun.(*ast.SelectorExpr); ok && len(args) == 1 {
			q.parameter(sel.X, args[0])
		}
		q.follow(c.Fun)
		return true
	case "MultipartReader":
		q.multipart = true
	case "readJSON", "readStrictJSON", "decodeStrictJSON", "decodeBody", "decodeJSON", "decodeJSONLimit", "fsDecode":
		q.request = append(q.request, q.value(args[2]))
	case "writeJSON", "writeSession", "writeApps", "writeConnectorResponse", "respond", "respondConnection":
		index := 2
		if name == "writeSession" || name == "writeApps" {
			index = 3
		}
		if name == "writeJSON" {
			if v := q.Info.Types[args[1]].Value; v != nil {
				if status, ok := constant.Int64Val(v); ok && status >= 300 {
					return false
				}
			}
			if file == "widgets.go" || file == "workspace_fs.go" && strings.HasPrefix(q.path, "POST /api/v1/fs/") {
				return false
			}
			if file == "feed_wire_jobs.go" && strings.HasSuffix(q.path, "/stream") {
				return false
			}
		}
		if id, ok := args[index].(*ast.Ident); ok && id.Name == "nil" {
			return false
		}
		value := q.value(args[index])
		if file == "file.go" {
			value.present = true
		}
		q.response = append(q.response, value)
	case "streamEvents":
		if !slices.Contains(q.query, "afterSeq") {
			q.query = append(q.query, "afterSeq")
		}
		sig := q.Info.TypeOf(args[len(args)-1]).Underlying().(*types.Signature)
		q.event = append(q.event, payload{typ: sig.Params().At(0).Type()})
	case "Sprintf":
		// A few SSE invalidations use a fixed format instead of a JSON encoder.
		if len(args) > 1 && strings.Contains(q.String(args[0]), `data: {"revision":%d}`) {
			f := types.NewField(c.Pos(), nil, "Revision", q.Info.TypeOf(args[len(args)-1]), false)
			q.event = append(q.event, payload{typ: types.NewStruct([]*types.Var{f}, []string{`json:"revision"`})})
		}
	case "Marshal":
		switch file {
		case "app_style.go":
			q.response = append(q.response, q.value(args[0]))
			return false
		case "identity.go", "assistant_status.go", "reset.go", "workspace_events.go":
		default:
			return false
		}
		q.event = append(q.event, q.value(args[0]))
	case "Encode":
		if file == "feed_wire_jobs.go" && strings.HasSuffix(q.path, "/stream") {
			q.event = append(q.event, q.value(args[0]))
		}
	case "browserError", "fail", "writeError", "fsError", "voiceFail", "failActivity", "failArtifactPDF":
		return false
	default:
		q.follow(c.Fun)
		return true
	}
	return false
}

func (q *scan) parameter(receiver, key ast.Expr) {
	t := q.Info.TypeOf(receiver)
	if t == nil || t.String() != "net/url.Values" {
		return
	}
	if k := q.String(key); k != "" && !slices.Contains(q.query, k) {
		q.query = append(q.query, k)
	}
}
