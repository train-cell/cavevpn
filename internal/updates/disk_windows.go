package updates

import (
	"errors"
	"os"
)

// Windows writes folder entries through its own journal.
func syncFolder(string) error { return nil }

// point switches a link to another folder. Windows cannot replace a link to a
// folder in one step. If the computer stops between the two, Guard puts the
// link back from the notes, which are written first.
func point(link, target string) error {
	temporary := link + ".new"
	if err := os.Remove(temporary); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Symlink(target, temporary); err != nil {
		return err
	}
	if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(temporary, link)
}
