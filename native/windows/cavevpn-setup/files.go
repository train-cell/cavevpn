package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
)

const agentFile = "cavevpn-agent.exe"

// programs are the only files that are taken over. Windows looks for libraries
// beside a program first, so any other file from a download folder could end up
// running with the rights of the system.
var programs = []string{agentFile, "cavevpn.exe", "cavevpn-setup.exe", "unbound.exe", "wireguard.dll"}

const (
	fresh  = ".new" // copied, not used yet
	former = ".old" // the version before, until the new one has started
)

// swap exchanges the programs in dir. A program that is running can be renamed
// but not overwritten, so every step is a rename and can be taken back.
type swap struct {
	dir   string
	names []string // what the new package brings
	moved []string // what is already in its place
}

// prepare copies the programs of from beside those in dir. Nothing that is in
// use changes. A program that from does not have stays as it is.
func prepare(from, dir string, create func(path string) (*os.File, error)) (*swap, error) {
	if err := tidy(dir); err != nil {
		return nil, err
	}
	s := &swap{dir: dir}
	for _, n := range programs {
		err := copyFile(filepath.Join(from, n), s.path(n+fresh), create)
		if n != agentFile && errors.Is(err, os.ErrNotExist) && !exists(filepath.Join(from, n)) {
			continue
		}
		if err != nil {
			return nil, errors.Join(err, tidy(dir))
		}
		s.names = append(s.names, n)
	}
	return s, nil
}

func (s *swap) path(name string) string { return filepath.Join(s.dir, name) }

// apply puts the new programs in place. After an error the old ones are back.
func (s *swap) apply() error {
	for _, n := range s.names {
		if exists(s.path(n)) {
			if err := os.Rename(s.path(n), s.path(n+former)); err != nil {
				return errors.Join(err, s.back())
			}
		}
		s.moved = append(s.moved, n)
		if err := os.Rename(s.path(n+fresh), s.path(n)); err != nil {
			return errors.Join(err, s.back())
		}
	}
	return nil
}

// back returns to the programs from before apply.
func (s *swap) back() error {
	var errs []error
	for _, n := range slices.Backward(s.moved) {
		if exists(s.path(n)) {
			errs = append(errs, os.Rename(s.path(n), s.path(n+fresh)))
		}
		if exists(s.path(n + former)) {
			errs = append(errs, os.Rename(s.path(n+former), s.path(n)))
		}
	}
	s.moved = nil
	return errors.Join(append(errs, tidy(s.dir))...)
}

// finish removes the old programs. later takes one that is still running.
func (s *swap) finish(later func(path string) error) error {
	var errs []error
	for _, n := range s.names {
		errs = append(errs, discard(s.path(n+former), later))
	}
	return errors.Join(errs...)
}

// tidy ends what an interrupted run left behind: an old program without a
// successor returns, everything else that is not in use goes.
func tidy(dir string) error {
	for _, n := range programs {
		p := filepath.Join(dir, n)
		if exists(p+former) && !exists(p) {
			if err := os.Rename(p+former, p); err != nil {
				return err
			}
		}
		for _, rest := range []string{p + fresh, p + former} {
			if err := os.Remove(rest); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// remove takes the programs away again. What somebody else put into the folder
// stays, and then the folder stays too.
func remove(dir string, later func(path string) error) error {
	var errs []error
	for _, n := range programs {
		p := filepath.Join(dir, n)
		errs = append(errs, discard(p+fresh, later), discard(p+former, later))
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			// It is running, probably this very program. Under its own name it would
			// also be removed at the next start if it was installed again by then.
			if err := os.Rename(p, p+former); err != nil {
				errs = append(errs, err)
				continue
			}
			errs = append(errs, discard(p+former, later))
		}
	}
	if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		left, rerr := os.ReadDir(dir)
		if rerr == nil && !slices.ContainsFunc(left, func(e os.DirEntry) bool { return !isOurs(e.Name()) }) {
			errs = append(errs, later(dir))
		}
	}
	return errors.Join(errs...)
}

func isOurs(name string) bool {
	return slices.ContainsFunc(programs, func(n string) bool { return name == n+former })
}

func discard(path string, later func(string) error) error {
	err := os.Remove(path)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return later(path)
}

func copyFile(from, to string, create func(string) (*os.File, error)) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := create(to)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
