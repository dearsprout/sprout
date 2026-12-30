package update

import (
	"os"

	"golang.org/x/sys/unix"
)

func cloneFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer dst.Close()
	if err = unix.IoctlFileClone(int(dst.Fd()), int(src.Fd())); err != nil {
		os.Remove(to)
	}
	return err
}
