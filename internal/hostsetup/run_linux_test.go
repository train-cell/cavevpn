//go:build linux

package hostsetup

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The way back starts by itself and can meet somebody who removes the project
// in the same moment. The second one waits until the first one is done.
func TestOnlyOneChangesTheSetupAtATime(t *testing.T) {
	file := filepath.Join(t.TempDir(), "program")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	release, err := alone(t.Context(), file)
	if err != nil {
		t.Fatal(err)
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
}
