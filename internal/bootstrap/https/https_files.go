package https

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/dearsprout/sprout/internal/config"
	"golang.org/x/sys/unix"
)

const caFile = "ca.pem"

// A missing tls directory denotes a fresh instance. An existing directory with
// no bundle may have lost a trusted CA, so only an explicit reset can repair it.
// Pin the directory for the entire read or publish, including the final rename.
func openLocalCA(home string, create, reset bool, extraIPs ...net.IP) (*localCA, error) {
	dir := filepath.Join(home, "tls")
	fresh := false
	if create || reset {
		err := os.Mkdir(dir, 0700)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return nil, errors.New("无法创建本机 CA 目录")
		}
		fresh = err == nil
	}
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if !create && !reset && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("无法安全打开 tls 目录，请检查权限和符号链接")
	}
	defer d.Close()
	info, err := d.Stat()
	if err != nil || !ownedByService(info) || info.Mode().Perm() != 0700 && (!reset || d.Chmod(0700) != nil) {
		return nil, errors.New("tls 目录须归服务用户所有且权限为 0700")
	}
	fd := int(d.Fd())
	if !fresh && !reset {
		f, err := unix.Openat(fd, caFile, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, errors.New("本机 CA 文件缺失或无法安全打开，请检查权限和符号链接")
		}
		file := os.NewFile(uintptr(f), caFile)
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() || !ownedByService(info) || info.Mode().Perm() != 0600 || info.Sys().(*syscall.Stat_t).Nlink != 1 {
			return nil, errors.New("本机 CA 必须是服务用户独占的普通文件，权限为 0600")
		}
		const limit = 16 << 10
		raw, err := io.ReadAll(io.LimitReader(file, limit+1))
		if err != nil || len(raw) > limit {
			return nil, errors.New("无法读取本机 CA 文件或文件过大")
		}
		return parseLocalCA(raw, time.Now())
	}
	cfg := config.Config{Home: home}
	if err := cfg.InitializeInstance(); err != nil {
		return nil, err
	}
	ca, err := newLocalCA(cfg.InstanceID, time.Now(), extraIPs...)
	if err != nil {
		return nil, errors.New("无法生成本机 CA")
	}
	raw, err := ca.encode()
	if err != nil || publishCA(fd, raw, reset) != nil {
		return nil, errors.New("无法安全写入本机 CA 文件")
	}
	return ca, nil
}

func ownedByService(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid()
}

// As with publishCredential, creation never overwrites and rotation replaces
// atomically. All names are relative to a checked directory descriptor.
func publishCA(dir int, raw []byte, replace bool) error {
	name := fmt.Sprintf(".ca-%s", rand.Text())
	fd, err := unix.Openat(dir, name, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(dir, name, 0)
	f := os.NewFile(uintptr(fd), name)
	_, writeErr := f.Write(raw)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	if replace {
		return unix.Renameat(dir, name, dir, caFile)
	}
	return unix.Linkat(dir, name, dir, caFile, 0)
}
