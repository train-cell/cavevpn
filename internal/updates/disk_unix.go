//go:build unix

package updates

import (
	"errors"
	"os"
	"path/filepath"
)

// syncFolder makes new names in a folder survive a power cut.
func syncFolder(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// point switches a link to another folder in one step. There is no moment
// without a version.
func point(link, target string) error {
	temporary := link + ".new"
	if err := os.Remove(temporary); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Symlink(target, temporary); err != nil {
		return err
	}
	if err := os.Rename(temporary, link); err != nil {
		return err
	}
	return syncFolder(filepath.Dir(link))
}
