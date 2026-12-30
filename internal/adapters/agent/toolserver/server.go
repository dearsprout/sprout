// Package toolserver exposes one run's tools over loopback MCP Streamable HTTP.
package toolserver

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

const (
	maxBody       = 2 << 20
	maxConcurrent = 16
	latest        = "2025-11-25"
)

type Server struct{}

var _ external.ToolServer = Server{}

type service struct {
	ctx      context.Context
	cancel   context.CancelFunc
	endpoint external.Endpoint
	addr     string
	host     external.ToolHost
	http     *http.Server
	slots    chan struct{}
	mu       sync.Mutex
	calls    map[string]*entry
}

func (Server) Open(parent context.Context, h external.ToolHost) (external.ToolListener, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	addr := ln.Addr().String()
	s := &service{ctx: ctx, cancel: cancel, host: h, addr: addr, endpoint: external.Endpoint{WireName: wire, List: h.List, URL: "http://" + addr + "/mcp", Token: rand.Text() + rand.Text()},
		slots: make(chan struct{}, maxConcurrent), calls: make(map[string]*entry)}
	s.http = &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second,
		MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	go s.http.Serve(ln)
	return s, nil
}

func (s *service) Endpoint() external.Endpoint { return s.endpoint }
func (s *service) Close() error {
	s.cancel()
	// Revoke before draining the last reply. A stalled peer cannot pin a run.
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if err := s.http.Shutdown(ctx); err != nil {
		return s.http.Close()
	}
	return nil
}

func supported(v string) bool { return v == latest || v == "2025-06-18" || v == "2025-03-26" }

func (s *service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	origins := r.Header.Values("Origin")
	if r.Host != s.addr || len(origins) > 1 || len(origins) == 1 && origins[0] != "http://"+s.addr {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	values := r.Header.Values("Authorization")
	if s.ctx.Err() != nil || len(values) != 1 || subtle.ConstantTimeCompare([]byte(values[0]), []byte("Bearer "+s.endpoint.Token)) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.URL.Path != "/mcp" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if version := r.Header.Get("MCP-Protocol-Version"); version != "" && !supported(version) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	s.post(w, r)
}

type request struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}
type object = map[string]any

func (s *service) post(w http.ResponseWriter, r *http.Request) {
	if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
		return
	}
	var req request
	if json.Unmarshal(data, &req) != nil || req.Version != "2.0" || req.Method == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if len(req.ID) == 0 {
		if !strings.HasPrefix(req.Method, "notifications/") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var id int64
	if req.ID[0] != '"' && (string(req.ID) == "null" || json.Unmarshal(req.ID, &id) != nil) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	reply := object{"jsonrpc": "2.0", "id": req.ID}
	var result any
	var invalid bool
	switch req.Method {
	case "initialize":
		var p struct{ ProtocolVersion string }
		if json.Unmarshal(req.Params, &p) != nil {
			invalid = true
			break
		}
		if !supported(p.ProtocolVersion) {
			p.ProtocolVersion = latest
		}
		result = object{"protocolVersion": p.ProtocolVersion, "capabilities": object{"tools": object{}, "resources": object{}}, "serverInfo": object{"name": "sprout", "version": "1"}}
	case "ping":
		result = object{}
	case "tools/list":
		result = object{"tools": list(s.host.List())}
	case "resources/list":
		result = object{"resources": []object{guide(s.host.List())}}
	case "resources/templates/list":
		result = object{"resourceTemplates": []object{}}
	case "resources/read":
		var p struct{ URI string }
		if g := guide(s.host.List()); json.Unmarshal(req.Params, &p) != nil || p.URI != g["uri"] {
			invalid = true
		} else {
			result = object{"contents": []object{{"uri": g["uri"], "mimeType": "text/plain", "text": g["description"]}}}
		}
	case "tools/call":
		result, invalid = s.call(req)
	default:
		reply["error"] = object{"code": -32601, "message": "Method not found"}
	}
	if invalid {
		reply["error"] = object{"code": -32602, "message": "Invalid params"}
	} else if result != nil {
		reply["result"] = result
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply)
}
