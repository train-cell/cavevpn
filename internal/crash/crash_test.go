package crash

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

type spec struct {
	key  [32]byte
	name string
}

//go:noinline
func breaks(how string, s spec) int {
	switch how {
	case "index":
		return int(s.key[len(s.name)*len(os.Args)+100])
	case "error":
		panic(errors.New("no route to " + s.name))
	}
	return 0
}

// TestReportNamesThePlaceAndNothingElse starts itself again and breaks there.
func TestReportNamesThePlaceAndNothingElse(t *testing.T) {
	s := spec{name: "secret-host.example"}
	for i := range s.key {
		s.key[i] = byte(0xa1 + i)
	}
	if how := os.Getenv("CRASH_TEST"); how != "" {
		done := make(chan struct{})
		go func() {
			if os.Getenv("CRASH_PLAIN") == "" {
				defer Report()
			}
			breaks(how, s)
			close(done) // not deferred: that also runs on the way to the report, and the test could end before it
		}()
		<-done
		return
	}
	for how, want := range map[string]string{"index": "panic: runtime error: index out of range", "error": "panic: a value of type *errors.errorString"} {
		run := func(more ...string) string {
			c := exec.Command(os.Args[0], "-test.run=^TestReportNames")
			c.Env = append(append(os.Environ(), "CRASH_TEST="+how), more...)
			b, err := c.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 2 {
				t.Errorf("%s: it goes on: %v", how, err)
			}
			return string(b)
		}
		part := fmt.Sprintf("%#x, %#x, %#x", s.key[0], s.key[1], s.key[2])
		if plain := run("CRASH_PLAIN=1"); !strings.Contains(plain, part) {
			t.Errorf("%s: the report of Go shows no part of the key any more, so this package is not needed\n%s", how, plain)
		}
		got := run("GOTRACEBACK=none")
		if !strings.Contains(got, want) || !strings.Contains(got, "crash.breaks:") {
			t.Errorf("%s: it does not say what broke where\n%s", how, got)
		}
		if strings.Contains(got, "0xa1") || strings.Contains(got, s.name) {
			t.Errorf("%s: it says too much\n%s", how, got)
		}
	}
}

// TestSignalsOfACrashPrintNoArguments sends itself what a crash would send.
func TestSignalsOfACrashPrintNoArguments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("nobody can send these signals on Windows")
	}
	if os.Getenv("CRASH_SIGNAL") != "" {
		if os.Getenv("CRASH_PLAIN") == "" {
			Signals()
		}
		fmt.Println("ready")
		time.Sleep(time.Minute)
		return
	}
	signals := []syscall.Signal{syscall.SIGQUIT, syscall.SIGABRT}
	if runtime.GOOS == "linux" { // the only one that says who sent this one
		signals = append(signals, syscall.SIGSEGV)
	}
	for _, s := range signals {
		run := func(more ...string) string {
			var out strings.Builder
			c := exec.Command(os.Args[0], "-test.run=^TestSignalsOfACrash")
			c.Env = append(append(os.Environ(), "CRASH_SIGNAL=1", "GOTRACEBACK=none"), more...)
			c.Stderr = &out
			ready, err := c.StdoutPipe()
			if err == nil {
				err = c.Start()
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ready.Read(make([]byte, 5)); err != nil {
				t.Fatal(err)
			}
			if err := c.Process.Signal(s); err != nil {
				t.Fatal(err)
			}
			var exit *exec.ExitError
			if err := c.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 2 {
				t.Errorf("%v: %v", s, err)
			}
			return out.String()
		}
		if plain := run("CRASH_PLAIN=1"); !strings.Contains(plain, "goroutine ") {
			t.Errorf("%v: Go keeps quiet by itself now, so Signals is not needed\n%s", s, plain)
		}
		if got := run(); got != fmt.Sprintf("ended by a signal: %v\n", s) {
			t.Errorf("%v: it prints\n%s", s, got)
		}
	}
}
