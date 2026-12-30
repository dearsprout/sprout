// Package icons serves verified PNGs and WebP illustrations from the shared 3D catalogue.
package icons

import (
	"archive/zip"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"io"
	"strings"

	icons "github.com/dearsprout/sprout/internal/features/icons/contract"
)

//go:embed icons
var archive string

type icon struct {
	file *zip.File
	etag string
}

var byName = loadIcons()

func loadIcons() map[string]*icon {
	index, err := indexIcons(archive, icons.Names())
	if err != nil {
		panic(fmt.Errorf("embedded icons: %w", err))
	}
	return index
}

func indexIcons(raw string, names []string) (map[string]*icon, error) {
	index := make(map[string]*icon, len(names))
	err := readArchive(raw, names, ".png", func(name string, file *zip.File, data []byte) {
		index[name] = &icon{file: file, etag: fmt.Sprintf("%x", sha256.Sum256(data))}
	})
	return index, err
}

func readArchive(raw string, names []string, suffix string, visit func(string, *zip.File, []byte)) error {
	z, err := zip.NewReader(strings.NewReader(raw), int64(len(raw)))
	if err != nil {
		return err
	}
	files := make(map[string]*zip.File, len(z.File))
	for _, f := range z.File {
		if files[f.Name] != nil || f.Method != zip.Store || !f.Mode().IsRegular() ||
			f.UncompressedSize64 == 0 || f.UncompressedSize64 >= 512<<10 || f.CompressedSize64 != f.UncompressedSize64 {
			return fmt.Errorf("invalid or duplicate icon entry %q", f.Name)
		}
		files[f.Name] = f
	}
	for _, name := range names {
		filename := name + suffix
		file := files[filename]
		if file == nil {
			return fmt.Errorf("missing icon %q", filename)
		}
		delete(files, filename)
		// Reading each entry to EOF checks the ZIP CRC before serving it.
		data, err := readFile(file)
		if err != nil {
			return fmt.Errorf("read %q: %w", filename, err)
		}
		visit(name, file, data)
	}
	for extra := range files {
		return fmt.Errorf("uncatalogued icon %q", extra)
	}
	return nil
}

func readFile(file *zip.File) ([]byte, error) {
	f, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func Valid(name string) bool { return byName[name] != nil }

func ETag(name string) string {
	if item := byName[name]; item != nil {
		return item.etag
	}
	return ""
}

func PNG(name string) ([]byte, error) {
	item := byName[name]
	if item == nil {
		return nil, fmt.Errorf("unknown icon %q", name)
	}
	return readFile(item.file)
}
