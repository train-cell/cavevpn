// Package crash says where the service broke without saying what it held.
package crash

import (
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
)

// Report is the last thing that a goroutine defers at its start, so it runs
// before anything else when that panics. It writes the kind of the fault and the
// functions it was in, and ends the program.
//
// Go's own report also prints the first bytes of every argument, and an
// argument can be a key. The service therefore runs with GOTRACEBACK=none. That
// alone would leave a line without any place in it.
func Report() {
	r := recover()
	if r == nil {
		return
	}
	fmt.Fprint(os.Stderr, text(r))
	os.Exit(2)
}

// Signals ends the program when somebody sends it one of the signals of a crash.
// For those Go prints all goroutines with their arguments, whatever GOTRACEBACK
// says. A fault of the program itself does not come this way: it is a panic, and
// Report tells about it.
//
// What is left is a fault inside Go's runtime, such as a stack without end. Its
// report cannot be turned off. macOS does not say who sent SIGSEGV, SIGBUS or
// SIGFPE, so there Go takes those from outside for such a fault too.
func Signals() {
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGQUIT, syscall.SIGILL, syscall.SIGTRAP, syscall.SIGABRT, syscall.SIGBUS, syscall.SIGFPE, syscall.SIGSEGV)
	go func() {
		fmt.Fprintf(os.Stderr, "ended by a signal: %v\n", <-c)
		os.Exit(2)
	}()
}

func text(r any) string {
	var b strings.Builder
	// The text of the runtime holds types and indexes. Any other value may hold
	// names and addresses, so only its type is told.
	if e, ok := r.(runtime.Error); ok {
		b.WriteString("panic: " + e.Error() + "\n")
	} else {
		fmt.Fprintf(&b, "panic: a value of type %T\n", r)
	}
	pc := make([]uintptr, 32)
	frames := runtime.CallersFrames(pc[:runtime.Callers(3, pc)])
	for {
		f, more := frames.Next()
		if !strings.HasPrefix(f.Function, "runtime.") {
			fmt.Fprintf(&b, "  %s:%d\n", f.Function, f.Line)
		}
		if !more {
			return b.String()
		}
	}
}
