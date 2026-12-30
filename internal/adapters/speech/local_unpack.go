package speech

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const unpackLimit = 96 << 20

var errArchive = errors.New("本机听写程序包无效")

// Only flat, versioned files are accepted. Defer creating links until all
// writes are complete so a link can never redirect an archive write.
func unpack(ctx context.Context, dir, archive string) error {
	f, err := os.Open(archive)
	if err != nil {
		return errDisk
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return errArchive
	}
	defer gz.Close()
	limited := &io.LimitedReader{R: contextReader{ctx, gz}, N: unpackLimit}
	tr := tar.NewReader(limited)
	stage := filepath.Join(dir, "unpacking")
	if os.RemoveAll(stage) != nil || os.Mkdir(stage, 0700) != nil {
		return errDisk
	}
	defer os.RemoveAll(stage)
	links := map[string]string{}
	seen := map[string]bool{}
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || len(seen) >= 512 || h.Size < 0 || h.Size > unpackLimit-total {
			return errArchive
		}
		total += h.Size
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir && strings.TrimSuffix(name, "/") == llamaVersion {
			continue
		}
		leaf, ok := strings.CutPrefix(name, llamaVersion+"/")
		if !ok || !safeLeaf(leaf) || seen[leaf] {
			return errArchive
		}
		seen[leaf] = true
		switch h.Typeflag {
		case tar.TypeSymlink:
			target := strings.TrimPrefix(h.Linkname, "./")
			if !safeLeaf(target) {
				return errArchive
			}
			links[leaf] = target
		case tar.TypeReg:
			mode := os.FileMode(0600)
			if leaf == "llama-server" {
				mode = 0700
			}
			out, err := os.OpenFile(filepath.Join(stage, leaf), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				return errDisk
			}
			_, err = io.Copy(out, tr)
			closeErr := out.Close()
			if err != nil || closeErr != nil {
				return errDisk
			}
		default:
			return errArchive
		}
	}
	if _, err = io.Copy(io.Discard, limited); err != nil || limited.N <= 0 || regularSize(filepath.Join(stage, "llama-server")) == 0 {
		return errArchive
	}
	for leaf, target := range links {
		if !seen[target] || os.Symlink(target, filepath.Join(stage, leaf)) != nil {
			return errArchive
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	final := filepath.Join(dir, llamaVersion)
	if os.RemoveAll(final) != nil || os.Rename(stage, final) != nil {
		return errDisk
	}
	return nil
}
func safeLeaf(s string) bool {
	return s != "" && s != "." && s != ".." && path.Base(s) == s && !strings.ContainsAny(s, "\\:\x00")
}
