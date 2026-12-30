package cli

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type Options struct {
	install *Install
	Login   struct {
		Type    string   `yaml:"type"`
		Argv    []string `yaml:"argv"`
		Domains []string `yaml:"domains"`
		URL     string   `yaml:"url"`
		Code    string   `yaml:"code"`
	} `yaml:"login"`
	Status                  []string          `yaml:"status"`
	Logout                  []string          `yaml:"logout"`
	Env                     map[string]string `yaml:"env"`
	Deny                    []string          `yaml:"deny"`
	urlPattern, codePattern *regexp.Regexp
}

var (
	cliID      = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	cliDomain  = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	cliEnv     = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	privateEnv = regexp.MustCompile(`(^|_)(HOME|PATH|XDG|SHELL|BASH|ENV|LD|DYLD|GIT|SSH|DBUS|NODE|PYTHON|RUBY|PERL|PROXY|DEBUG|TOKEN|SECRET|KEY|PASSWORD|AUTH|COOKIE|CREDENTIALS?|SESSION|PAGER|BROWSER|EDITOR|TMPDIR)(_|$)`)
)

func (o *Options) Validate(commands map[string]string, methods []cc.Method) error {
	login := o.Login
	for k, v := range o.Env {
		if !cliEnv.MatchString(k) || privateEnv.MatchString(k) || len(v) > 512 || strings.HasPrefix(v, "/") || slices.Contains(strings.Split(v, "/"), "..") || strings.ContainsFunc(v, unicode.IsControl) || strings.Contains(strings.ReplaceAll(v, "${HOME}", ""), "$") {
			return fmt.Errorf("sprout.env: 不允许的变量或值 %q", k)
		}
	}
	for _, prefix := range o.Deny {
		if !manifest.ValidCommand(prefix) || len(prefix) > 128 {
			return fmt.Errorf("sprout.deny: 无效命令前缀 %q", prefix)
		}
	}
	for name, argv := range map[string][]string{"login.argv": login.Argv, "status": o.Status, "logout": o.Logout} {
		if len(argv) == 0 || len(argv) > 64 || !manifest.ValidID.MatchString(argv[0]) {
			return fmt.Errorf("sprout.%s: 需要以命令名开头的参数数组", name)
		}
		for _, v := range argv {
			if v == "" || len(v) > 1024 || strings.ContainsFunc(v, unicode.IsControl) {
				return fmt.Errorf("sprout.%s: 无效参数", name)
			}
		}
		if _, err := (cc.Invocation{Argv: argv}).MatchCLI(nil, o.Deny); !errors.Is(err, cc.ErrPermissionDenied) {
			return fmt.Errorf("sprout.deny 必须覆盖 %s", name)
		}
	}
	if len(commands) == 0 || len(commands) > 256 {
		return errors.New("commands 需要 1 至 256 项")
	}
	for key, id := range commands {
		words := strings.Split(key, " ")
		if !slices.ContainsFunc(methods, func(m cc.Method) bool { return m.ID == id }) || len(key) > 128 || slices.ContainsFunc(words, func(s string) bool { return !manifest.ValidID.MatchString(s) }) {
			return fmt.Errorf("commands: %q 必须由完整命令词组成并指向方法", key)
		}
		if _, err := (cc.Invocation{Argv: words}).MatchCLI(nil, o.Deny); err != nil {
			return fmt.Errorf("commands: %q 已被禁止", key)
		}
	}
	switch login.Type {
	case "secret":
		if len(login.Domains) > 0 || login.Code != "" || login.URL != "" {
			return errors.New("secret 登录不能配置网址或验证码")
		}
		return nil
	case "url", "device_code":
	default:
		return errors.New("sprout.login.type 必须为 device_code、url 或 secret")
	}
	if len(login.Domains) == 0 {
		return errors.New("sprout.login.domains 不能为空")
	}
	for _, domain := range login.Domains {
		if len(domain) > 253 || !cliDomain.MatchString(domain) {
			return errors.New("sprout.login.domains 仅接受小写完整域名")
		}
	}
	compile := func(key, expr string) (*regexp.Regexp, error) {
		re, err := regexp.Compile(expr)
		if len(expr) > 512 || err != nil || re.NumSubexp() != 1 {
			return nil, fmt.Errorf("sprout.login.%s 需要含一个捕获组的正则表达式", key)
		}
		return re, nil
	}
	var err error
	o.urlPattern, err = compile("url", login.URL)
	if err != nil {
		return err
	}
	if login.Type == "device_code" {
		o.codePattern, err = compile("code", login.Code)
	} else if login.Code != "" {
		return errors.New("url 登录不能配置验证码")
	}
	return err
}

type Files struct {
	Builtin                            bool
	Descriptor, Manifest, Manual, Icon []byte
	Digest                             [32]byte
}

func ReadSource(home, id string, builtin fs.FS) (Files, error) {
	var files Files
	src := builtin
	files.Builtin = true
	prefix := "connectors/" + id + "/"
	root, err := os.OpenRoot(home)
	if err != nil {
		return files, cc.ErrUnavailable
	}
	defer root.Close()
	for _, name := range []string{"extensions", "extensions/connectors", "extensions/connectors/" + id} {
		st, e := root.Lstat(name)
		if errors.Is(e, fs.ErrNotExist) {
			break
		}
		if e != nil || !st.IsDir() {
			return files, errors.New("连接器包必须位于真实目录内")
		}
		if name == "extensions/connectors/"+id {
			prefix = name + "/"
			src = root.FS()
			files.Builtin = false
		}
	}
	entries, err := fs.ReadDir(src, strings.TrimSuffix(prefix, "/"))
	if err != nil {
		return files, errors.New("无法读取连接器目录")
	}
	for _, entry := range entries {
		switch entry.Name() {
		case "connector.yaml", "manifest.yaml", "CONNECTOR.md", "icon.png":
			if !entry.Type().IsRegular() {
				return files, fmt.Errorf("%s 只允许普通文件", entry.Name())
			}
		default:
			return files, errors.New("连接器包只接受 connector.yaml、manifest.yaml、CONNECTOR.md 和 icon.png")
		}
	}
	hash := sha256.New()
	fmt.Fprintln(hash, prefix)
	for _, item := range []struct {
		name  string
		limit int64
		dest  *[]byte
	}{
		{"connector.yaml", 16 << 10, &files.Descriptor}, {"manifest.yaml", 128 << 10, &files.Manifest}, {"CONNECTOR.md", 32 << 10, &files.Manual}, {"icon.png", 512 << 10, &files.Icon},
	} {
		name := prefix + item.name
		info, err := fs.Lstat(src, name)
		if errors.Is(err, fs.ErrNotExist) && item.name == "icon.png" {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > item.limit {
			return files, fmt.Errorf("%s 需要普通文件，最大 %d 字节", item.name, item.limit)
		}
		f, err := src.Open(name)
		if err != nil {
			return files, fmt.Errorf("无法读取 %s", item.name)
		}
		data, err := io.ReadAll(io.LimitReader(f, item.limit+1))
		f.Close()
		if err != nil || int64(len(data)) != info.Size() {
			return files, fmt.Errorf("无法完整读取 %s", item.name)
		}
		*item.dest = data
		fmt.Fprintf(hash, "%s %d\n", item.name, len(data))
		hash.Write(data)
	}
	copy(files.Digest[:], hash.Sum(nil))
	return files, nil
}

func TrustedProgram(name string) (string, error) {
	if !manifest.ValidID.MatchString(name) {
		return "", cc.ErrUnavailable
	}
	for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"} {
		path, err := filepath.EvalSymlinks(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		if !strings.HasPrefix(path, "/opt/homebrew/Cellar/") && !strings.HasPrefix(path, "/usr/local/Cellar/") && !slices.Contains([]string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"}, filepath.Dir(path)) {
			continue
		}
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 && info.Mode().Perm()&0002 == 0 {
			return path, nil
		}
	}
	return "", cc.ErrUnavailable
}

func (o Options) InstallSpec() *Install { return o.install }
