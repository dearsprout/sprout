package chromium

import (
	"bufio"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

// Never forward a diagnostic line. Extract only a loader's bare library name.
var missingLibrary = regexp.MustCompile(`(?:error while loading shared libraries: (lib[A-Za-z0-9_+.-]{1,100}\.so(?:\.[0-9]+)*): cannot open shared object file|Library not loaded: (?:[^\r\n]*/)?(lib[A-Za-z0-9_+.-]{1,100}\.dylib)\s*$)`)

type startupFailure struct {
	sandbox, library, permission bool
	name                         string
}

func (s *startupFailure) read(r io.Reader, attached <-chan struct{}) {
	// ReadSlice bounds a single diagnostic even if the child never writes a
	// newline. After attachment keep draining without processing page output.
	reader := bufio.NewReaderSize(r, 8192)
	for {
		line, err := reader.ReadSlice('\n')
		select {
		case <-attached:
			_, _ = io.Copy(io.Discard, reader)
			return
		default:
		}
		if len(line) != 0 {
			msg := strings.ToLower(string(line))
			switch {
			case strings.Contains(msg, "no usable sandbox"), strings.Contains(msg, "failed to move to new namespace"):
				s.sandbox = true
			case strings.Contains(msg, "loading shared libraries"), strings.Contains(msg, "library not loaded"):
				s.library = true
				if match := missingLibrary.FindSubmatch(line); match != nil {
					s.name = string(match[1]) + string(match[2])
				}
			case strings.Contains(msg, "permission denied"):
				s.permission = true
			}
		}
		if err != nil && err != bufio.ErrBufferFull {
			return
		}
	}
}

func userNamespacesRestricted() bool {
	raw, err := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	return err == nil && strings.TrimSpace(string(raw)) == "1"
}

func (s startupFailure) diagnosis(executable string, restricted bool) *browsercontract.StartupError {
	e := &browsercontract.StartupError{}
	switch {
	case s.library:
		e.Reason = "浏览器启动失败，缺少系统依赖库"
		if s.name != "" {
			e.Reason += " " + s.name
		}
		e.Reason += "。请安装缺少的依赖库后重新启用浏览器。"
	case s.sandbox && restricted:
		e.Reason = "浏览器启动失败。系统启用了 Ubuntu 24.04 等版本默认的 AppArmor 限制，浏览器无法创建沙箱所需的用户命名空间。建议安装 Google Chrome 官方安装包，选择自动检测后重新启用浏览器。"
		e.Repair = appArmorRepair(executable)
	case s.sandbox:
		e.Reason = "浏览器启动失败，当前账号无法使用浏览器沙箱。请检查系统的沙箱权限，或安装 Google Chrome 官方安装包后重新启用浏览器。"
	case s.permission:
		e.Reason = "浏览器启动失败，系统拒绝执行浏览器程序。请检查执行权限后重新启用。"
	default:
		e.Reason = "浏览器启动失败，未能建立调试管道。请检查浏览器程序后重新启用。"
	}
	return e
}

func appArmorRepair(executable string) string {
	// Resolve the program actually selected by the launcher, never a path
	// from stderr. Quoting alone does not disable AppArmor glob expansion.
	path, err := filepath.EvalSymlinks(executable)
	if err != nil || !filepath.IsAbs(path) || !utf8.ValidString(path) ||
		strings.ContainsAny(path, "\\\"*?[]{}") || strings.IndexFunc(path, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return ""
	}
	hash := sha256.Sum256([]byte(path))
	profile := fmt.Sprintf("sprout-chrome-%x", hash[:8])
	return fmt.Sprintf(`也可以仅为当前程序放行 userns。请确认该路径下的程序可信，由用户本人在本机终端用管理员权限执行以下命令，然后重新启用浏览器。
sudo tee /etc/apparmor.d/%[1]s >/dev/null <<'SPROUT_APPARMOR' && sudo apparmor_parser -r /etc/apparmor.d/%[1]s
abi <abi/4.0>,
profile %[1]s "%[2]s" flags=(unconfined) {
  userns,
}
SPROUT_APPARMOR`, profile, path)
}
