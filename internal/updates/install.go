package updates

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	versionsFolder = "versions"
	currentLink    = "current"
	stagingPrefix  = ".new-"
	// In every version's folder: the checksum of the package it came from.
	originFile = ".cavevpn-package"
	// A new version gets this many starts to prove itself.
	mostStarts = 3
)

// Part is one updatable part as this installation has it.
//
//	Root/current            link to versions/1.2.0
//	Root/versions/1.2.0/    unpacked, never changed afterwards
//	Root/versions/1.1.0/    the version before it, for the way back
type Part struct {
	// Version is what runs now, as compiled into it.
	Version string
	// Root is empty when something else, such as a package manager, owns the
	// files of this part. It is then only compared, never replaced.
	Root string
	// Check tries a version before it is used, for example by starting its
	// program with a question about itself. It runs in the staging folder.
	Check func(ctx context.Context, folder string) error
	// Activate makes a version that is already in place take effect. For a
	// service it asks the system for a restart and may never return.
	Activate func(ctx context.Context) error
	// Healthy says whether the running version works.
	Healthy func(ctx context.Context) error
	// Restarts is true when the new version only runs after a restart. The
	// proof then happens in the new process.
	Restarts bool
	// Interrupts is true when taking the version into use can end a
	// connection.
	Interrupts bool
}

func (p Part) folder(version string) string { return filepath.Join(p.Root, versionsFolder, version) }

// use points the link at a version that is in place.
func (p Part) use(version string) error {
	if _, ok := parseVersion(version); !ok {
		return errors.New("not a version")
	}
	if _, err := os.Stat(p.folder(version)); err != nil {
		return err
	}
	return point(filepath.Join(p.Root, currentLink), filepath.Join(versionsFolder, version))
}

func (p Part) used() string {
	target, err := os.Readlink(filepath.Join(p.Root, currentLink))
	if err != nil {
		return ""
	}
	return filepath.Base(target)
}

// tidy removes unfinished work and versions nobody will return to.
func (p Part) tidy(keep ...string) {
	folder := filepath.Join(p.Root, versionsFolder)
	entries, err := os.ReadDir(folder)
	if err != nil {
		return
	}
	for _, e := range entries {
		kept := false
		for _, k := range keep {
			kept = kept || e.Name() == k
		}
		_, isVersion := parseVersion(e.Name())
		// Only what this package made; anything else in here is not ours.
		if !kept && (isVersion || strings.HasPrefix(e.Name(), stagingPrefix)) {
			os.RemoveAll(filepath.Join(folder, e.Name()))
		}
	}
}

// Guard runs before anything else in a program that updates itself. It counts
// the starts of a version on trial and goes back to the one before it when
// they are used up. When it returns true the program must end, so that the
// service manager starts the restored version.
//
// It covers a version that dies before it can judge itself. One that does not
// even start was already refused by its Check.
func Guard(folder, channel string, part Part) bool {
	n := readNotes(folder)
	r := n.part(channel)
	if part.Root == "" || r.Trial == nil {
		return false
	}
	if part.used() != r.Trial.To {
		// The computer stopped before the link moved, or in the short moment
		// Windows needs to replace it. The old version simply goes on.
		wasMissing := part.used() == ""
		from := r.Trial.From
		r.Trial, r.Reason = nil, Interrupted
		if wasMissing && part.use(from) != nil {
			return false
		}
		return n.save() == nil && wasMissing
	}
	r.Trial.Starts++
	if r.Trial.Starts <= mostStarts {
		// Unable to count means unable to notice a loop, so go back at once.
		if n.save() == nil {
			return false
		}
	}
	return goBack(n, r, part, HealthFailed) == nil
}

// goBack returns to the version before the trial and remembers not to offer
// the failed one again.
func goBack(n *notes, r *record, part Part, reason string) error {
	// The link first: if the notes cannot be written, the old version still
	// runs, and the next start sorts the notes out.
	if err := part.use(r.Trial.From); err != nil {
		return err
	}
	r.Failed, r.Reason, r.Trial, r.Manifest = r.Trial.To, reason, nil, nil
	return n.save()
}

// stage downloads a version and leaves it checked and unpacked in its folder.
func (m *Module) stage(ctx context.Context, part Part, manifest *Manifest, progress func(string)) string {
	versions := filepath.Join(part.Root, versionsFolder)
	if err := os.MkdirAll(versions, 0o755); err != nil {
		return diskReason(err)
	}
	if part.ready(manifest) {
		return ""
	}
	if part.used() == manifest.Version {
		return Interrupted // What is in use is never replaced under its feet.
	}
	work := filepath.Join(versions, stagingPrefix+manifest.Version)
	archive, folder := filepath.Join(work, "package"), filepath.Join(work, "files")
	if err := errors.Join(os.RemoveAll(work), os.Mkdir(work, 0o700)); err != nil {
		return diskReason(err)
	}
	reason := func() string {
		progress("PREPARING")
		if why := m.download(ctx, manifest, archive); why != "" {
			return why
		}
		m.step("downloaded")
		progress("VERIFYING")
		if err := unpack(archive, folder); err != nil {
			if errors.Is(err, errUnsafe) {
				return Unsafe
			}
			return diskReason(err)
		}
		if err := writeOrigin(folder, manifest); err != nil {
			if errors.Is(err, os.ErrExist) {
				return Unsafe // The package brought a name that is ours.
			}
			return diskReason(err)
		}
		m.step("unpacked")
		if part.Check != nil {
			limited, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if part.Check(limited, folder) != nil {
				return CheckFailed
			}
		}
		m.step("checked")
		// A folder with this name that came from another package makes room.
		if err := os.Rename(part.folder(manifest.Version), filepath.Join(work, "other")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return diskReason(err)
		}
		if err := os.Rename(folder, part.folder(manifest.Version)); err != nil {
			return diskReason(err)
		}
		if err := syncFolder(versions); err != nil {
			return diskReason(err)
		}
		return ""
	}()
	os.RemoveAll(work)
	m.step("staged")
	return reason
}

// activate takes a staged version into use. The notes are written before the
// link moves, so every later start knows that this version is on trial.
func (m *Module) activate(ctx context.Context, channel string, part Part, version string) string {
	m.mu.Lock()
	r := m.notes.part(channel)
	r.Trial = &trial{From: part.Version, To: version}
	r.Reason = ""
	err := m.notes.save()
	if err != nil {
		r.Trial = nil
	}
	m.mu.Unlock()
	if err != nil {
		return diskReason(err)
	}
	m.step("noted")
	err = part.use(version)
	m.step("switched")
	if err == nil && part.Activate != nil {
		err = part.Activate(ctx)
	}
	m.step("activated")
	if err == nil && part.Restarts {
		return "" // The new process decides.
	}
	if err == nil && part.Healthy != nil {
		limited, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		err = part.Healthy(limited)
	}
	if err != nil {
		m.mu.Lock()
		back := goBack(m.notes, r, part, HealthFailed)
		m.mu.Unlock()
		if back == nil && part.Activate != nil {
			part.Activate(ctx) //nolint:errcheck // the old version is in place either way
		}
		return HealthFailed
	}
	m.commit(channel, part)
	return ""
}

// commit ends a successful trial. The version before it stays for the way
// back, older ones go.
func (m *Module) commit(channel string, part Part) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.notes.part(channel)
	if r.Trial == nil {
		return
	}
	r.Previous, r.Failed, r.Reason = r.Trial.From, "", ""
	to := r.Trial.To
	if offer := m.offers[channel]; offer == nil || offer.Version == to {
		r.Manifest = nil // A newer one that came meanwhile stays on offer.
	}
	r.Trial = nil
	if m.notes.save() != nil {
		// Without a note the next start counts this one again and judges it
		// again. Nothing is lost.
		r.Trial = &trial{From: r.Previous, To: to}
		return
	}
	m.step("committed")
	m.versions[channel] = to
	part.tidy(to, r.Previous)
}

// ready tells whether a version is unpacked, checked and waiting. Only a
// finished folder ever gets its name, and it has to come from the package that
// this manifest describes.
func (p Part) ready(manifest *Manifest) bool {
	if p.Root == "" {
		return false
	}
	origin, err := os.ReadFile(filepath.Join(p.folder(manifest.Version), originFile))
	return err == nil && string(origin) == manifest.SHA256
}

func writeOrigin(folder string, manifest *Manifest) error {
	file, err := os.OpenFile(filepath.Join(folder, originFile), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = file.WriteString(manifest.SHA256)
	return errors.Join(err, file.Sync(), file.Close(), syncFolder(folder))
}
