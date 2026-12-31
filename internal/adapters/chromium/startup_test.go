package chromium

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	apps "github.com/dearsprout/sprout/internal/features/apps/contract"
)

func TestStartupDiagnosis(t *testing.T) {
	for _, tc := range []struct{ stderr, want string }{
		{"/private/fixture: error while loading shared libraries: libnspr4.so: cannot open shared object file: No such file or directory", "缺少系统依赖库 libnspr4.so"},
		{"dyld: Library not loaded: /private/fixture/libxyz.1.dylib\n", "缺少系统依赖库 libxyz.1.dylib"},
		{"error while loading shared libraries: /private/fixture/libabc.so: cannot open shared object file", "缺少系统依赖库。"},
		{"error while loading shared libraries: libabc.so;fixture: cannot open shared object file", "缺少系统依赖库。"},
		{"Permission denied /private/fixture", "执行权限"},
		{"sandbox warning\n/private/fixture", "调试管道"},
		{"No usable sandbox! /private/fixture", "浏览器沙箱"},
	} {
		var diag startupFailure
		diag.read(strings.NewReader(tc.stderr), nil)
		got := diag.diagnosis("", false)
		if !strings.Contains(got.Error(), tc.want) || strings.Contains(got.Error(), "fixture") || got.Repair != "" {
			t.Fatal(got, tc.want)
		}
	}
}

func TestAppArmorRepairOnlyForSelectedExecutable(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "test % ' $(echo injected) chrome")
	if err := os.WriteFile(exe, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "alias")
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(exe)
	if err != nil {
		t.Fatal(err)
	}
	var diag startupFailure
	diag.read(io.MultiReader(strings.NewReader("No usable sand"), strings.NewReader("box! /private/other\nPermission denied\n")), nil)
	failure := diag.diagnosis(link, true)
	local := browsercontract.StartupMessage(fmt.Errorf("wrapper: %w", failure))
	for _, want := range []string{"AppArmor", "Google Chrome 官方安装包", "重新启用", "管理员权限", "sudo tee /etc/apparmor.d/", "<<'SPROUT_APPARMOR'", "sudo apparmor_parser -r", `"` + real + `" flags=(unconfined)`, "  userns,"} {
		if !strings.Contains(local, want) {
			t.Fatal(want, local)
		}
	}
	if !errors.Is(failure, browsercontract.ErrUnavailable) || browsercontract.ErrorCode(failure) != "unavailable" ||
		strings.Contains(failure.Error(), dir) || strings.Contains(failure.Error(), "sudo") || strings.Contains(local, "/private/other") ||
		strings.Contains(local, "--no-sandbox") || strings.Contains(local, "sysctl") || strings.Contains(local, link) {
		t.Fatal(local)
	}
	// Parse shell syntax only. No command in the generated instructions runs.
	_, command, _ := strings.Cut(failure.Repair, "\n")
	check := exec.Command("/bin/sh", "-n")
	check.Stdin = strings.NewReader(command + "\n")
	if err := check.Run(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bad\nname", `bad"quote`, `bad\escape`, "any*", "one?", "[range]", "@{HOME}"} {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, nil, 0700); err != nil || appArmorRepair(file) != "" {
			t.Fatal(name, err)
		}
	}
	if appArmorRepair(dir) != "" || appArmorRepair(filepath.Join(dir, "missing")) != "" {
		t.Fatal("command offered for missing program")
	}
}

func TestLaunchDiagnosticsAcrossConsumers(t *testing.T) {
	home := t.TempDir()
	exe := filepath.Join(home, "chrome")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho '/private/fixture: error while loading shared libraries: libnss3.so: cannot open shared object file' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{ProfileDir: filepath.Join(home, "profiles")}
	check := func(l *Launcher, want string) {
		t.Helper()
		_, launch := l.Launch(t.Context())
		_, audit := l.RenderAppAudit(t.Context(), apps.PreviewSource{}, nil)
		pdf := l.PrintPDF(t.Context(), "", io.Discard)
		_, svg := l.RenderSVG(t.Context(), []byte("<svg></svg>"))
		for _, err := range []error{launch, audit, pdf, svg} {
			if !errors.Is(err, browsercontract.ErrUnavailable) || browsercontract.ErrorCode(err) != "unavailable" ||
				!strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "fixture") || strings.Contains(err.Error(), home) {
				t.Fatalf("want %q, got %v", want, err)
			}
		}
	}
	missing := managed(t.Context(), home, cfg, nil, release("linux/amd64"), "")
	check(missing, `setup.install(item="browser")`)
	l := managed(t.Context(), home, cfg, nil, release("linux/amd64"), exe)
	check(l, "缺少系统依赖库 libnss3.so")
	if item := l.BrowserItem(); item.State != "failed" || !strings.Contains(item.Reason, "libnss3.so") {
		t.Fatal(item)
	}
	l.ApplySettings("disabled", "")
	check(l, "已停用")
}

func TestLinuxPrivateProbeUsesStablePathWithoutActivation(t *testing.T) {
	home := t.TempDir()
	d := release("linux/amd64")
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	h := &zip.FileHeader{Name: d.folder() + "/" + d.executable}
	h.SetMode(0700)
	w, err := z.CreateHeader(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(w, "#!/bin/sh\ncase \"$0\" in *.install-*) exit 2;; esac\necho 'No usable sandbox!' >&2\nexit 1\n"); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	d.size, d.digest = int64(buf.Len()), fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))
	calls := 0
	rt := installTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, ContentLength: d.size, Body: io.NopCloser(bytes.NewReader(buf.Bytes()))}, nil
	})
	cfg := Config{ProfileDir: filepath.Join(home, "profiles")}
	runtimeDir := filepath.Join(home, "browser-runtime")
	if err := os.Mkdir(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, "enabled"), []byte(d.digest), 0600); err != nil {
		t.Fatal(err)
	}
	l := managed(t.Context(), home, cfg, rt, d, "")
	l.InstallBrowser(t.Context())
	l.WaitInstall()
	path := filepath.Join(home, "browser-runtime", d.folder(), "chrome")
	if item := l.BrowserItem(); item.State != "failed" || !strings.Contains(item.Reason, "沙箱") || strings.Contains(item.Reason, ".install-") || l.install.pending != path || appArmorRepair(path) == "" {
		t.Fatal(item, l.install.pending)
	}
	if _, _, err := l.prepareBrowser(t.Context(), "", l.install.pending); err == nil || !strings.Contains(err.Error(), "沙箱") || calls != 1 {
		t.Fatal(err, calls)
	}
	if l.Available() || managed(t.Context(), home, cfg, rt, d, "").Available() {
		t.Fatal("failed probe activated the browser")
	}
}

func TestStartupStderrDrainsAndDoesNotWaitForDescendant(t *testing.T) {
	// Exercise the actual process and pipe lifecycle without a Chrome binary.
	dir := t.TempDir()
	exe := filepath.Join(dir, "browser")
	if err := os.WriteFile(exe, []byte(`#!/bin/sh
dd if=/dev/zero bs=65536 count=16 >&2 2>/dev/null
echo done >&4
read ready <&3
sleep 2 3<&- 4>&- &
exit 0
`), 0700); err != nil {
		t.Fatal(err)
	}
	e := &engine{profile: t.TempDir(), closed: make(chan struct{}), stopLifecycle: func() bool { return true }}
	var diag startupFailure
	if err := e.startProcess(exe, "", 1, &diag); err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	close(e.attached)
	if err := e.pipe.out.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if line, err := e.pipe.reader.ReadString('\n'); err != nil || line != "done\n" {
		t.Fatal("child blocked writing stderr", err)
	}
	if _, err := e.pipe.in.WriteString("ready\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.exited:
	case <-time.After(400 * time.Millisecond):
		t.Fatal("Wait stalled on inherited stderr")
	}
}
