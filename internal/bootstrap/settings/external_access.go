package settings

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	resetadapter "github.com/dearsprout/sprout/internal/adapters/reset"
	"github.com/dearsprout/sprout/internal/bootstrap/service"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func (cfg Options) accessPath() (string, error) {
	path := filepath.Join(cfg.Home, "access.sha256")
	if cfg.ExternalAccess != nil && cfg.ExternalAccess.TokenDigestFile != "" {
		path = cfg.ExternalAccess.TokenDigestFile
	}
	files := resetadapter.Files{Home: cfg.Home, Workspace: cfg.WorkspaceDir, Instance: cfg.InstanceID}
	if err := files.ValidateProtected(path, path+".session-key"); err != nil {
		return "", err
	}
	return path, nil
}

func (cfg Options) OpenExternalAccess() (*server.ExternalAccess, error) {
	a := cfg.ExternalAccess
	direct := cfg.DirectAuthEnabled()
	if a == nil && !direct {
		return nil, nil
	}
	path, err := cfg.accessPath()
	if err != nil {
		return nil, err
	}
	if _, err := readAccessDigest(path); err != nil {
		if direct && a == nil && errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("非本机监听默认开启密钥登录，请先运行 sprout access-token 生成访问令牌（若确需免登，可在 config.yaml 中设置 settings.auth: off）")
		}
		return nil, err
	}
	key, err := persistentAccessKey(path + ".session-key")
	if err != nil {
		return nil, err
	}
	out := &server.ExternalAccess{
		DirectAuth: direct,
		SessionKey: key,
		ReadDigest: func() ([32]byte, error) { return readAccessDigest(path) },
	}
	if a != nil {
		out.PublicOrigin = a.PublicOrigin
		out.LANOrigin = a.LANOrigin
		out.TrustedProxies = a.TrustedProxies
		out.LANCIDRs = a.LANCIDRs
	}
	return out, nil
}

func readAccessFile(path string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Geteuid() || !info.Mode().IsRegular() || info.Mode().Perm()&0177 != 0 || info.Size() > limit {
		return nil, errors.New("access credentials must be private regular files owned by the service user")
	}
	return io.ReadAll(io.LimitReader(f, limit+1))
}

func readAccessDigest(path string) ([32]byte, error) {
	var digest [32]byte
	raw, err := readAccessFile(path, 65)
	if err != nil {
		return digest, err
	}
	if len(raw) == 65 && raw[64] == '\n' {
		raw = raw[:64]
	}
	if len(raw) != 64 {
		return digest, errors.New("expected a SHA-256 hex digest")
	}
	if _, err := hex.Decode(digest[:], raw); err != nil {
		return [32]byte{}, errors.New("expected a SHA-256 hex digest")
	}
	return digest, nil
}

func persistentAccessKey(path string) ([32]byte, error) {
	raw, err := readAccessFile(path, 32)
	if errors.Is(err, os.ErrNotExist) {
		var key [32]byte
		if _, err := rand.Read(key[:]); err != nil {
			return key, err
		}
		if err := service.PublishCredential(path, key[:], false); err != nil && !errors.Is(err, os.ErrExist) {
			return [32]byte{}, err
		}
		raw, err = readAccessFile(path, 32)
	}
	if err != nil {
		return [32]byte{}, err
	}
	if len(raw) != 32 {
		return [32]byte{}, errors.New("expected a 32-byte access session key")
	}
	return [32]byte(raw), nil
}

func (cfg Options) GenerateAccessToken(rotate bool) (string, error) {
	if err := service.EnsureHome(cfg.Home); err != nil {
		return "", err
	}
	if err := cfg.InitializeInstance(); err != nil {
		return "", err
	}
	path, err := cfg.accessPath()
	if err != nil {
		return "", err
	}
	if rotate {
		if _, err := readAccessDigest(path); err != nil {
			return "", err
		}
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(random[:])
	digest := sha256.Sum256([]byte(token))
	if err := service.PublishCredential(path, []byte(hex.EncodeToString(digest[:])+"\n"), rotate); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", errors.New("access token already exists, use access-token rotate to replace it")
		}
		return "", err
	}
	return token, nil
}
