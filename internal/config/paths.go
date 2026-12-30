package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

func DataHome(home string) (string, error) {
	if home == "" {
		home = os.Getenv("SPROUT_HOME")
	}
	if home == "" {
		base := os.Getenv("XDG_DATA_HOME")
		if runtime.GOOS == "darwin" || base == "" {
			account, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			base = filepath.Join(account, ".local", "share")
			if runtime.GOOS == "darwin" {
				base = filepath.Join(account, "Library", "Application Support")
			}
		}
		home = filepath.Join(base, "sprout")
	}
	if !filepath.IsAbs(home) {
		return "", errors.New("SPROUT_HOME must be an absolute path")
	}
	return filepath.Clean(home), nil
}

func loadDirectoriesFrom(get func(string) string) (string, string, error) {
	cache, workspace := get("SPROUT_CACHE_DIR"), get("SPROUT_WORKSPACE_DIR")
	if cache == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return "", "", err
		}
		cache = filepath.Join(base, "sprout")
	}
	if workspace == "" {
		account, err := os.UserHomeDir()
		if err != nil {
			return "", "", err
		}
		workspace = filepath.Join(account, ".sprout")
	}
	for _, item := range []struct{ name, value string }{
		{"SPROUT_CACHE_DIR", cache}, {"SPROUT_WORKSPACE_DIR", workspace},
	} {
		if !filepath.IsAbs(item.value) {
			return "", "", fmt.Errorf("%s must be an absolute path", item.name)
		}
	}
	return filepath.Clean(cache), filepath.Clean(workspace), nil
}

func (c Config) AssistantHome() string {
	if c.InstanceID == "" {
		return ""
	}
	return filepath.Join(c.WorkspaceDir, c.InstanceID)
}

func (c Config) CacheDir() string {
	if c.InstanceID == "" || c.CacheRoot == "" {
		return ""
	}
	return filepath.Join(c.CacheRoot, c.InstanceID)
}

// ReadInstanceID never initializes a directory. A missing ID is only valid
// before the first database is created.
func (c Config) ReadInstanceID() (string, error) {
	f, err := os.OpenFile(filepath.Join(c.Home, "instance-id"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		for _, db := range []string{filepath.Join(c.Home, "sprout.db"), c.DatabasePath} {
			if db == "" {
				continue
			}
			if _, e := os.Lstat(db); e == nil {
				return "", errors.New("已有数据库但缺少 instance-id，请恢复该实例的编号文件")
			} else if !errors.Is(e, os.ErrNotExist) {
				return "", e
			}
		}
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("instance-id: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return "", errors.New("instance-id 必须为当前用户所有的 0600 普通文件")
	}
	b, err := io.ReadAll(io.LimitReader(f, 34))
	if err != nil {
		return "", err
	}
	id := strings.TrimSuffix(string(b), "\n")
	if _, err := hex.DecodeString(id); err != nil || len(id) != 32 || strings.ToLower(id) != id {
		return "", errors.New("instance-id 必须为 32 位小写十六进制编号")
	}
	return id, nil
}

// InitializeInstance publishes once without overwriting a concurrent winner.
// The caller owns and validates the private data directory.
func (c *Config) InitializeInstance() error {
	id, err := c.ReadInstanceID()
	if err != nil {
		return err
	}
	if c.InstanceID != "" && c.InstanceID != id {
		return errors.New("instance-id 已变化，请重新加载配置")
	}
	if id == "" {
		var buf [16]byte
		if _, err = rand.Read(buf[:]); err != nil {
			return err
		}
		f, err := os.CreateTemp(c.Home, ".instance-id-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		if _, err = f.WriteString(hex.EncodeToString(buf[:])); err == nil {
			err = f.Sync()
		}
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			return err
		}
		if err = os.Link(f.Name(), filepath.Join(c.Home, "instance-id")); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		dir, err := os.Open(c.Home)
		if err != nil {
			return err
		}
		defer dir.Close()
		if err = dir.Sync(); err != nil {
			return err
		}
		id, err = c.ReadInstanceID()
		if err != nil {
			return err
		}
	}
	if id == "" {
		return errors.New("instance-id 已变化，请重新加载配置")
	}
	c.InstanceID = id
	return nil
}
