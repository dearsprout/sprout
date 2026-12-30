package cliarchive

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"testing"
)

func Build(t *testing.T, zipFile bool, name string, link bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	if zipFile {
		z := zip.NewWriter(&buf)
		h := &zip.FileHeader{Name: name}
		if link {
			h.SetMode(os.ModeSymlink | 0700)
		}
		f, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(f, "sample"); err != nil {
			t.Fatal(err)
		}
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		h := &tar.Header{Name: name, Mode: 0700, Size: 6}
		if link {
			h.Typeflag = tar.TypeLink
			h.Linkname = "other"
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if !link {
			if _, err := io.WriteString(tw, "sample"); err != nil {
				t.Fatal(err)
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}
