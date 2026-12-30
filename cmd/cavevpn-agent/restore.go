package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/engine/rescue"
	"github.com/train-cell/cavevpn/internal/storage"
)

const restoreName = "restore-settings"

// restore brings back the daily copy of the settings. The service never does
// that by itself: the copy is older, and only a person can say whether that is
// better than nothing.
type restore struct {
	lang  string
	yes   bool
	in    io.Reader
	out   io.Writer
	dir   string
	admin bool
	// What a person types.
	command, start, stop string
	lock                 func(wait time.Duration) (io.Closer, error)
}

var restoreWords = map[string][2]string{
	"rights":  {"Χρειάζονται δικαιώματα διαχειριστή. Γράψε:\n  %s", "This needs the rights of an administrator. Type:\n  %s"},
	"held":    {"Η υπηρεσία λειτουργεί και χρησιμοποιεί τις ρυθμίσεις. Σταμάτησέ την πρώτα:\n  %s\nΜετά γράψε ξανά:\n  %s", "The service is running and uses the settings. Stop it first:\n  %s\nThen type again:\n  %s"},
	"none":    {"Δεν υπάρχει αντίγραφο (%s). Δεν άλλαξε τίποτα.", "There is no copy (%s). Nothing was changed."},
	"useless": {"Ούτε το αντίγραφο διαβάζεται από αυτή την έκδοση (%s). Δεν άλλαξε τίποτα.", "This version cannot read the copy either (%s). Nothing was changed."},
	"about":   {"Το αντίγραφο είναι από τις %s. Ό,τι άλλαξες μετά δεν υπάρχει μέσα του.\nΤο τωρινό αρχείο δεν σβήνεται.", "The copy is from %s. What you changed after that is not in it.\nThe present file is not deleted."},
	"ask":     {"Να επιστρέψει το αντίγραφο; [ν/Ο]", "Bring the copy back? [y/N]"},
	"kept":    {"Δεν άλλαξε τίποτα.", "Nothing was changed."},
	"failed":  {"Δεν έγινε. Οι ρυθμίσεις έμειναν όπως ήταν. Έλεγξε τον δίσκο.", "That did not work. The settings are as they were. Check the disk."},
	"done":    {"Οι ρυθμίσεις επέστρεψαν. Ξεκίνα την υπηρεσία:\n  %s", "The settings are back. Start the service:\n  %s"},
	"aside":   {"Το αρχείο που ήταν εκεί λέγεται τώρα:\n  %s\nΣβήσε το όταν δεν το χρειάζεσαι.", "The file that was there is now called:\n  %s\nDelete it when you do not need it."},
}

func (r restore) say(key string, args ...any) {
	i := 1
	if r.lang == "el" {
		i = 0
	}
	fmt.Fprintf(r.out, restoreWords[key][i]+"\n", args...)
}

func (r restore) run() int {
	if !r.admin {
		r.say("rights", r.command+" "+restoreName)
		return rescue.Cannot
	}
	// The service cannot start in the middle of this.
	lock, err := r.lock(2 * time.Second)
	if err != nil {
		r.say("held", r.stop, r.command+" "+restoreName)
		return rescue.Cannot
	}
	defer lock.Close()
	backup, path := filepath.Join(r.dir, engine.BackupFile), filepath.Join(r.dir, engine.DatabaseFile)
	made, err := storage.CheckCopy(backup)
	switch {
	case errors.Is(err, os.ErrNotExist):
		r.say("none", backup)
		return rescue.Attention
	case err != nil:
		r.say("useless", backup)
		return rescue.Attention
	}
	r.say("about", made.Local().Format("2006-01-02 15:04"))
	if !r.yes {
		r.say("ask")
		line, _ := bufio.NewReader(r.in).ReadString('\n')
		if !slices.Contains([]string{"y", "yes", "ν", "ναι"}, strings.ToLower(strings.TrimSpace(line))) {
			r.say("kept")
			return rescue.Attention
		}
	}
	aside, err := storage.RestoreAgent(backup, path, time.Now())
	if err != nil {
		r.say("failed")
		return rescue.Attention
	}
	r.say("done", r.start)
	if aside != "" {
		r.say("aside", aside)
	}
	return rescue.Fine
}
