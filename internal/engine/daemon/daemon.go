// Package daemon is the agent as a process: one owner of the network, the
// channel for the app, and the engine between them.
package daemon

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/train-cell/cavevpn/internal/agentapi"
	"github.com/train-cell/cavevpn/internal/contracts"
	"github.com/train-cell/cavevpn/internal/engine"
	"github.com/train-cell/cavevpn/internal/engine/rescue"
	"github.com/train-cell/cavevpn/internal/ipc"
)

// Config is what the program puts together for one operating system.
type Config struct {
	Engine    engine.Options // Boot, Mono, Users and SignedIn are filled in when empty
	Transport ipc.Transport
	// Modules are the other parts of the agent. Some of them read from the
	// engine, so they are made after it.
	Modules func(*engine.Engine) []agentapi.Module
	// Locked runs when no other agent can be there any more, to clean up after
	// one that was killed.
	Locked func()
	Ready  func() // the agent answers now
}

// A recovery may be at work. It takes seconds, and the service manager would
// otherwise count this as a failed start.
const lockWait = 20 * time.Second

// Run is the whole life of the agent. When ctx ends it stops and leaves the
// system as it is, so a restart never opens a guard for a moment.
func Run(ctx context.Context, c Config) error {
	if err := Prepare(c.Engine.Dir); err != nil {
		return err
	}
	lock, err := rescue.Lock(filepath.Join(c.Engine.Dir, rescue.LockFile), lockWait)
	if err != nil {
		return err
	}
	defer lock.Close()
	if c.Locked != nil {
		c.Locked()
	}
	if c.Engine.Boot == "" {
		if c.Engine.Boot, err = bootID(); err != nil {
			return err
		}
	}
	if c.Engine.Mono == nil {
		c.Engine.Mono = sinceBoot
	}
	if c.Engine.SignedIn == nil {
		c.Engine.SignedIn = signedIn
	}
	if c.Engine.Users == nil {
		if c.Engine.Users, err = Users(c.Engine.Dir); err != nil {
			return err
		}
	}
	if c.Engine.Managed, err = Managed(c.Engine.Dir); err != nil {
		return err
	}
	e, err := engine.Open(c.Engine)
	if err != nil {
		return err
	}
	if c.Modules != nil {
		if err := e.Add(c.Modules(e)...); err != nil {
			return errors.Join(err, e.Close())
		}
	}
	srv := ipc.NewServer(c.Transport, e.Hub(), e)
	if err := srv.Listen(); err != nil {
		return errors.Join(err, e.Close())
	}
	served := make(chan error, 1)
	go func() { srv.Serve(); served <- nil }()
	if err := e.Start(); err != nil {
		srv.Close()
		return errors.Join(err, e.Close())
	}
	if c.Ready != nil {
		c.Ready()
	}
	select {
	case <-ctx.Done():
		srv.Close()
		<-served
		return e.Close()
	case err := <-served:
		return errors.Join(err, e.Close())
	}
}

const usersFile = "users"

// userID is a number on Linux and macOS and a security identifier on Windows.
var userID = regexp.MustCompile(`^([0-9]{1,10}|S-1-[0-9-]{1,180})$`)

const managedFile = "managed.json"

// ErrManaged means that the profile of the administrator is there and cannot be
// read. The agent does not start then: without it, people could go below a limit
// that the administrator believes to be in place.
var ErrManaged = errors.New("the managed profile cannot be read")

// Managed is the profile of the administrator, or nil.
func Managed(dir string) (*contracts.Profile, error) {
	f, err := os.Open(filepath.Join(dir, managedFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrManaged
	}
	defer f.Close()
	p, err := engine.ReadManaged(f)
	if err != nil {
		return nil, ErrManaged
	}
	return p, nil
}

// Manage puts the profile of the administrator in place. A file that does not
// fit changes nothing. The agent reads it when it starts.
func Manage(dir, file string) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if _, err := engine.ReadManaged(bytes.NewReader(b)); err != nil {
		return err
	}
	return put(dir, managedFile, b)
}

// Unmanage takes it away again.
func Unmanage(dir string) error {
	err := os.Remove(filepath.Join(dir, managedFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// ErrUser means that a text is not the ID of a user.
var ErrUser = errors.New("not a user ID")

// Users are the people who may use the app on this computer.
func Users(dir string) ([]string, error) {
	f, err := os.Open(filepath.Join(dir, usersFile))
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := []string{}
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		if id := strings.TrimSpace(lines.Text()); userID.MatchString(id) {
			out = append(out, id)
		}
	}
	return out, lines.Err()
}

// Allow records one more user. The installer calls it, and the agent reads the
// list when it starts.
func Allow(dir, id string) error {
	if !userID.MatchString(id) {
		return ErrUser
	}
	if err := Prepare(dir); err != nil {
		return err
	}
	have, err := Users(dir)
	if err != nil || slices.Contains(have, id) {
		return err
	}
	return put(dir, usersFile, []byte(strings.Join(append(have, id), "\n")+"\n"))
}

// put writes a file in one step, so nobody ever reads half of it.
func put(dir, name string, b []byte) error {
	if err := Prepare(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, name)
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}
