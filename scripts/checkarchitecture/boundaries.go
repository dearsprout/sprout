package main

import (
	"go/ast"
	"go/types"
	"regexp"
	"strconv"
	"strings"
)

// Same-driver subpackages share one implementation boundary. Other drivers
// exchange data only through ports wired by bootstrap.
var driverPorts = words(`
runtime/engine/external runtime/agent runtime/job runtime/job/progress runtime/llm runtime/tool runtime/prompt runtime/hook
capabilities/browser/contract capabilities/connector capabilities/web
capabilities/imaging capabilities/sandbox/exec capabilities/sandbox/files
capabilities/sandbox/host capabilities/sandbox/process capabilities/skill
security/review security/review/permission`)

// A package containing a port can also contain executable services. Restrict
// direct function calls to data constructors, codecs and value projections.
var portFunctions = map[string]string{
	"capabilities/browser/contract": "ErrorCode OrdinaryInput TargetApproval",
	"capabilities/connector":        "ParseDeviceSnapshot",
	"capabilities/imaging":          "ImportImage",
	"capabilities/sandbox/exec":     "LoginName LoginPaths PrivateName",
	"capabilities/sandbox/files":    "Code Immutable MemoryPath ModelPlainText ReplaceText Normalize Paginate PersonaID PersonaNames",
	"capabilities/sandbox/host":     "EncodeKeys ProcessID",
	"runtime/agent":                 "Assistant Effects Text ToolResult View",
	"runtime/job":                   "NextCron",
	"runtime/job/progress":          "New Acquire CallID",
	"runtime/llm":                   "Progress",
	"security/review":               "CurrentReviewCall Identity",
	"security/review/permission":    "ApprovalAction Decisions Origin SiteID ValidDecision",
}

// Public operations declared alongside domain implementations. Contract and
// api packages expose their public surface directly.
var featurePorts = map[string]string{
	"features/voice/catalog": "ErrVoiceCatalogUnknown VoiceService",
	"features/artifacts/pdf": "CheckSource ErrBusy ErrInvalidText ErrTooLarge ErrUnavailable ErrUnsupported MediaTypes",
	"features/feed":          "DecodeCursor WireFrame WireService",
	"features/icons":         "ETag PNG Valid",
	"features/ideas":         "Get List",
	"features/identity":      "Defaults DocumentService MaxImageSize MediaService PrepareImage PreparedImage Profile ResolveAvatar Slot Update",
	"features/modelsettings": "ErrUnavailable SettingsService",
	"features/prompts":       "Apply Catalog Defaults Export Info Open Reset Resolve Snapshot Validate WithSnapshot",
	"features/reset":         "ErrBusy Controller",
	"features/apps":          "StaticPagePreviewPolicy ValidStaticPageVersion",
}

var parsers = map[string]string{
	"capabilities/web":       "ParseSource SourceDef",
	"capabilities/connector": "Manifest ParseManifest",
	"capabilities/mcp":       "Parse ServerConfig",
	"capabilities/skill":     "Parse ResourceReader Skill ParseManaged",
}

func words(v string) map[string]bool {
	m := map[string]bool{}
	for _, s := range strings.Fields(v) {
		m[s] = true
	}
	return m
}

var retired = strings.Fields("store extensions features/chat/state capabilities/automation")
var vocabulary = regexp.MustCompile(`(?i)feed|chat|session|workspace|skill|browser|connector|proactivity|onboarding|sprout|persona|approval|delegation|会话|技能|浏览器|工作区|定时任务|灵感`)

func under(path, prefix string) bool { return path == prefix || strings.HasPrefix(path, prefix+"/") }
func layer(path string) string       { first, _, _ := strings.Cut(path, "/"); return first }
func domain(path string) string      { _, rest, _ := strings.Cut(path, "/"); return layer(rest) }

// A domain may split its contract by subdomain, such as features/apps/dynamic/contract.
func contract(path string) bool {
	p := strings.Split(path, "/")
	return (len(p) == 3 || len(p) == 4) && p[0] == "features" && p[1] != "" && p[2] != "" && p[len(p)-1] == "contract"
}

// io and io/fs are abstract streams. net/url, mime, path, encoding and
// crypto codecs work on values. Tests use host-backed fixtures separately.
func concreteIO(path string) bool {
	switch path {
	case "os", "os/exec", "io/ioutil", "syscall", "net", "net/rpc", "net/smtp", "net/textproto", "net/http", "net/http/httputil", "net/http/httptest", "net/http/pprof", "database/sql", "golang.org/x/sys/unix", "golang.org/x/sys/windows":
		return true
	}
	return under(path, "net/http") || under(path, "database/sql") || under(path, "os/exec")
}
func importViolation(from, dep string) string {
	src := strings.TrimPrefix(from, internal)
	a := layer(src)
	if (a == "runtime" || a == "capabilities" || under(src, "adapters/search")) && concreteIO(dep) {
		return "concrete I/O in " + a
	}
	if !strings.HasPrefix(dep, internal) {
		if (a == "runtime" || a == "shared") && strings.Contains(layer(dep), ".") {
			return "standard library only"
		}
		return ""
	}
	dst := strings.TrimPrefix(dep, internal)
	b := layer(dst)
	if src == "features/tool" || dst == "features/tool" {
		return "features/tool only groups tool subpackages"
	}
	for _, old := range retired {
		if under(src, old) || under(dst, old) {
			return "retired package " + old
		}
	}
	if under(src, "runtime/engine/external") && (b != "runtime" || !words("agent job tool llm prompt hook")[domain(dst)]) {
		return "external engine requires kernel ports"
	}
	if under(src, "runtime/engine/dispatch") && dst != "runtime/agent" {
		return "dispatch requires agent contracts"
	}
	if (src == "adapters/agent/codex" || src == "adapters/agent/acp") && dst == "adapters/agent/internal/stdio" {
		return ""
	}
	if src == "adapters/agent/internal/stdio" && dst == "shared/procgroup" {
		return ""
	}
	if under(src, "adapters/agent") && dst != "runtime/engine/external" {
		return "agent drivers require external ports"
	}
	if under(dst, "adapters/agent") && a != "bootstrap" {
		return "agent drivers belong to bootstrap"
	}
	if under(dst, "runtime/engine/external") && a != "bootstrap" && !under(src, "adapters/agent") {
		return "external engine is private to bootstrap and its drivers"
	}
	if under(dep, builtinPath) && a != "bootstrap" && !under(from, builtinPath) {
		return "built-in implementation is private to bootstrap"
	}
	if under(from, agentPath) && under(dep, dispatchPath) {
		return "agent contracts cannot depend on dispatch"
	}
	if under(src, "adapters/search") && dst != "capabilities/web" {
		return "search drivers may only import web ports"
	}
	if under(dst, "adapters/search") && a != "bootstrap" {
		return "search factories belong to bootstrap"
	}
	if strings.HasPrefix(src, "adapters/connector/") && under(dst, "adapters/connector") {
		if under(src, "adapters/connector/internal") || !strings.HasPrefix(dst, "adapters/connector/internal/") {
			return "invalid connector dependency"
		}
	}
	if b == "adapters" && a != "bootstrap" && !(a == "adapters" && domain(src) == domain(dst)) {
		return "driver visible only inside its implementation and bootstrap"
	}
	if b == "registry" && a != "bootstrap" && a != "registry" {
		return "registry visible only to bootstrap"
	}
	switch a {
	case "shared":
		if b != "shared" {
			return "shared dependency"
		}
	case "runtime":
		if b != "runtime" && b != "shared" {
			return "upper layer in runtime"
		}
	case "capabilities", "security":
		if b != "shared" && b != "runtime" && b != a {
			return "upper layer in " + a
		}
		if a == "capabilities" && a == b && domain(src) != domain(dst) {
			return "cross-capability dependency"
		}
	case "adapters":
		if b != "shared" && b != "adapters" && !driverPorts[dst] && !contract(dst) {
			return "driver requires port or domain contract"
		}
	case "config":
		if b == "features" || b == "bootstrap" || b == "transport" {
			return "config must hold data only"
		}
	case "features":
		if domain(src) != "chat" && dst == "features/chat" {
			return "chat implementation is private to the conversation domain"
		}
		if b == "config" || b == "bootstrap" || b == "transport" {
			return "assembly dependency in feature"
		}
		if b == "features" && domain(src) != domain(dst) && (under(dst, "features/tools") || under(dst, "features/registry") || under(dst, "features/"+domain(dst)+"/tools")) {
			return "cross-domain tool registration"
		}
		// The prompt contract reads immutable embedded assets, never the catalog.
		// checkFeatureImports also checks that this package contains no code.
		if contract(src) && b == "features" && !contract(dst) && !(src == "features/prompts/contract" && dst == "features/prompts/blocks") {
			return "implementation in domain contract"
		}
	case "registry":
		if b != "shared" && b != "runtime" && b != "registry" && parsers[dst] == "" {
			return "registry may only parse declarations"
		}
	case "transport":
		if b == "shared" || b == "transport" || contract(dst) || featurePorts[dst] != "" || b == "features" && under(dst, "features/"+domain(dst)+"/api") {
			return ""
		}
		return "transport requires a public feature port"
	}
	return ""
}

func (c *checker) boundaries(path string, f *ast.File, info *types.Info) {
	src := strings.TrimPrefix(path, internal)
	for _, old := range retired {
		if under(src, old) {
			c.fail(f.Name, "retired package "+old)
		}
	}
	for _, im := range f.Imports {
		dep, err := strconv.Unquote(im.Path.Value)
		if err != nil {
			c.fail(im, "invalid import")
			continue
		}
		if reason := importViolation(path, dep); reason != "" {
			c.fail(im, reason+": "+dep)
		}
	}
	a := layer(src)
	ast.Inspect(f, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		if a == "shared" && vocabulary.MatchString(id.Name) {
			c.fail(id, "product vocabulary in shared")
		}
		obj := info.Uses[id]
		if obj == nil || obj.Pkg() == nil || obj.Parent() != obj.Pkg().Scope() || !strings.HasPrefix(obj.Pkg().Path(), internal) {
			return true
		}
		dep := strings.TrimPrefix(obj.Pkg().Path(), internal)
		var allowed string
		switch a {
		case "transport":
			if featurePorts[dep] == "" {
				return true
			}
			allowed = featurePorts[dep]
		case "registry":
			if parsers[dep] == "" {
				return true
			}
			allowed = parsers[dep]
		case "adapters":
			if !driverPorts[dep] {
				return true
			}
			if _, fn := obj.(*types.Func); !fn {
				if _, named := obj.(*types.TypeName); named && words("Manager Runner Executor Catalog Client Coordinator Dispatcher Scheduler Router Service Pages Observations")[obj.Name()] {
					c.fail(id, "concrete service in driver: "+dep+"."+obj.Name())
				}
				return true
			}
			allowed = portFunctions[dep]
		default:
			return true
		}
		if !strings.Contains(" "+allowed+" ", " "+obj.Name()+" ") {
			c.fail(id, "outside public port: "+dep+"."+obj.Name())
		}
		return true
	})
}
