package updates

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	mostFiles    = 20_000
	mostUnpacked = 2 << 30
)

var errUnsafe = errors.New("unsafe archive")

// unpack writes a .tar.gz into a new folder. The archive is signed, so this
// guards against mistakes in a release rather than against a stranger: only
// plain files and folders, only inside the folder, and never without end.
func unpack(archive, folder string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	compressed, err := gzip.NewReader(file)
	if err != nil {
		return errUnsafe
	}
	if err := os.Mkdir(folder, 0o755); err != nil {
		return err
	}
	// Every name is resolved inside the folder, whatever it looks like.
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	reader := tar.NewReader(compressed)
	var total int64
	files := 0
	for count := 0; ; count++ {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			if files == 0 {
				return errUnsafe
			}
			return syncFolder(folder)
		}
		if err != nil {
			return errUnsafe
		}
		name := strings.TrimSuffix(strings.TrimPrefix(header.Name, "./"), "/")
		if name == "" || name == "." {
			continue
		}
		total += header.Size
		if count >= mostFiles || total > mostUnpacked || strings.ContainsAny(name, "\\:\x00") ||
			!filepath.IsLocal(filepath.FromSlash(name)) {
			return errUnsafe
		}
		name = filepath.FromSlash(name)
		switch header.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if header.Mode&0o100 != 0 {
				mode = 0o755
			}
			if err := extract(root, name, mode, reader, header.Size); err != nil {
				return err
			}
			files++
		default:
			return errUnsafe
		}
	}
}

func extract(root *os.Root, name string, mode os.FileMode, from io.Reader, size int64) error {
	out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if errors.Is(err, os.ErrExist) {
		return errUnsafe
	}
	if err != nil {
		return err
	}
	_, err = io.CopyN(out, from, size)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		err = errUnsafe
	}
	if err == nil {
		// The umask of a service can be stricter than a program needs.
		err = errors.Join(out.Chmod(mode), out.Sync())
	}
	return errors.Join(err, out.Close())
}
