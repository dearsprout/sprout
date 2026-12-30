package cli

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"unicode"
)

var errArchive = errors.New("安装包内容无效")

func archivePath(name string) bool {
	return fs.ValidPath(name) && name != "." && !strings.ContainsAny(name, "\\:") && !strings.ContainsFunc(name, unicode.IsControl)
}

const (
	maxProgram  = 128 << 20
	maxUnpacked = 256 << 20
	maxEntries  = 4096
)

// The destination is a single pre-created file. No archive name is ever
// used as a filesystem path, even for auxiliary files or directories.
func extract(ctx context.Context, file *os.File, a Archive, out io.Writer) error {
	size, err := file.Seek(0, io.SeekEnd)
	if err != nil || size > maxArchive || !archivePath(a.Path) {
		return errArchive
	}
	src := io.NewSectionReader(file, 0, size)
	if strings.HasSuffix(a.URL, ".zip") {
		z, err := zip.NewReader(src, size)
		if err != nil || len(z.File) > maxEntries {
			return errArchive
		}
		var target *zip.File
		for _, f := range z.File {
			if !archivePath(strings.TrimSuffix(f.Name, "/")) || (!f.Mode().IsRegular() && !f.Mode().IsDir()) {
				return errArchive
			}
			if f.Name == a.Path {
				if target != nil || !f.Mode().IsRegular() || f.UncompressedSize64 > maxProgram {
					return errArchive
				}
				target = f
			}
		}
		if target == nil {
			return errArchive
		}
		body, err := target.Open()
		if err != nil {
			return errArchive
		}
		defer body.Close()
		return copyProgram(ctx, out, body, int64(target.UncompressedSize64))
	}
	gz, err := gzip.NewReader(src)
	if err != nil {
		return errArchive
	}
	defer gz.Close()
	limited := &io.LimitedReader{R: gz, N: maxUnpacked + 1}
	stream := tar.NewReader(limited)
	found := false
	for n := 0; n <= maxEntries; n++ {
		h, err := stream.Next()
		if err == io.EOF && found && limited.N > 0 {
			return nil
		}
		if err != nil || ctx.Err() != nil || !archivePath(strings.TrimSuffix(h.Name, "/")) ||
			(h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir) || h.Linkname != "" {
			return errArchive
		}
		if h.Name == a.Path {
			if found || h.Typeflag != tar.TypeReg {
				return errArchive
			}
			if err = copyProgram(ctx, out, stream, h.Size); err != nil {
				return errArchive
			}
			found = true
		}
	}
	return errArchive
}

func copyProgram(ctx context.Context, out io.Writer, src io.Reader, size int64) error {
	if size <= 0 || size > maxProgram || ctx.Err() != nil {
		return errArchive
	}
	n, err := io.Copy(out, io.LimitReader(src, size+1))
	if err != nil || n != size {
		return errArchive
	}
	return ctx.Err()
}
