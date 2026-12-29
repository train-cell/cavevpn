package main

import (
	"encoding/binary"
	"testing"

	"golang.org/x/sys/unix"
)

// What one read of the packet filter device returns: several frames, each behind
// a header and padded to a multiple of four.
func TestFramesOfOneRead(t *testing.T) {
	var b []byte
	for _, f := range []string{"first", "the second one"} {
		h := make([]byte, 20)
		binary.NativeEndian.PutUint32(h[8:], uint32(len(f)))
		binary.NativeEndian.PutUint32(h[12:], uint32(len(f)))
		binary.NativeEndian.PutUint16(h[16:], 18) // shorter than the structure, as on macOS
		b = append(append(b, h[:18]...), f...)
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
	}
	first, rest := nextFrame(b)
	second, end := nextFrame(rest)
	if string(first) != "first" || string(second) != "the second one" || len(end) != 0 {
		t.Errorf("%q %q %q", first, second, end)
	}
	if f, rest := nextFrame(b[:unix.SizeofBpfHdr+2]); f != nil || rest != nil {
		t.Errorf("half a frame: %q", f)
	}
}
