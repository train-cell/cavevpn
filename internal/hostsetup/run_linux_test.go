//go:build linux

package hostsetup

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The way back starts by itself and can meet somebody who removes the project
// in the same moment. The second one waits until the first one is done.
func TestOnlyOneChangesTheSetupAtATime(t *testing.T) {
	file := filepath.Join(t.TempDir(), "lock")
	release, err := alone(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	// Whoever can open the file can hold the lock.
	if i, err := os.Stat(file); err != nil || i.Mode().Perm() != 0o600 {
		t.Fatal(i, err)
	}
	short, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := alone(short, file); err == nil {
		t.Fatal("two at the same time")
	}
	next := make(chan error, 1)
	go func() {
		release, err := alone(t.Context(), file)
		if err == nil {
			release()
		}
		next <- err
	}()
	select {
	case <-next:
		t.Fatal("the second one did not wait")
	case <-time.After(300 * time.Millisecond):
	}
	release()
	select {
	case err := <-next:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the second one waits for good")
	}
	if _, err := os.Lstat(file); !os.IsNotExist(err) {
		t.Error("the lock stays behind:", err)
	}
}

// The second one has opened the file when the first one removes it, and the third
// one makes a new file with that name. Only the third one holds the lock.
func TestAnOldLockCountsForNothing(t *testing.T) {
	file := filepath.Join(t.TempDir(), "lock")
	release, err := alone(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.OpenFile(file, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	try := func(when string) {
		t.Helper()
		if mine, err := hold(second, file); mine || err != nil {
			t.Fatal(when, mine, err)
		}
	}
	try("while the first one has it")
	release()
	try("after the first one removed it")
	release, err = alone(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	try("while the third one has a new one")
	release()
}

// Many at once, again and again: never two at the same time, and everybody
// gets their turn.
func TestManyChangeTheSetupOneAfterTheOther(t *testing.T) {
	file := filepath.Join(t.TempDir(), "lock")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	var inside, twice atomic.Int32
	var all sync.WaitGroup
	for range 12 {
		all.Go(func() {
			for range 5 {
				release, err := alone(ctx, file)
				if err != nil {
					t.Error(err)
					return
				}
				if inside.Add(1) != 1 {
					twice.Add(1)
				}
				time.Sleep(time.Millisecond)
				inside.Add(-1)
				release()
			}
		})
	}
	all.Wait()
	if n := twice.Load(); n != 0 {
		t.Errorf("%d times two held the lock", n)
	}
}

func TestALinkIsNoLock(t *testing.T) {
	dir := t.TempDir()
	file, elsewhere := filepath.Join(dir, "lock"), filepath.Join(dir, "elsewhere")
	if err := os.Symlink(elsewhere, file); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := alone(ctx, file); err == nil {
		t.Error("it took a link for the lock")
	}
	if _, err := os.Lstat(elsewhere); !os.IsNotExist(err) {
		t.Error("it wrote where the link points to:", err)
	}
}
