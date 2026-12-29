package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"syscall"

	"golang.org/x/sys/unix"
)

// card reads and writes frames through a packet filter device (BPF), which only
// an administrator can open.
type card struct {
	fd   int
	buf  []byte
	left []byte // frames of the last read that nobody has taken yet
}

func openCard(name string) (frames, error) {
	fd, err := -1, error(unix.EBUSY)
	for n := 0; errors.Is(err, unix.EBUSY) && n < 256; n++ {
		fd, err = unix.Open(fmt.Sprintf("/dev/bpf%d", n), unix.O_RDWR|unix.O_CLOEXEC, 0)
	}
	if err != nil {
		return nil, fmt.Errorf("no packet filter device: %w", err)
	}
	size, err := syscall.SetBpfBuflen(fd, 1<<18) // before the card is chosen
	for _, step := range []func() error{
		func() error { return syscall.SetBpfInterface(fd, name) },
		func() error { return syscall.SetBpfImmediate(fd, 1) },
		func() error { return syscall.SetBpfHeadercmpl(fd, 1) },                   // the sender in the frame is ours
		func() error { return unix.IoctlSetPointerInt(fd, unix.BIOCSSEESENT, 0) }, // not what we write ourselves
		func() error { return syscall.SetBpfPromisc(fd, 1) },
	} {
		if err == nil {
			err = step()
		}
	}
	if err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return &card{fd: fd, buf: make([]byte, size)}, nil
}

func (c *card) Read() ([]byte, error) {
	for len(c.left) == 0 {
		n, err := unix.Read(c.fd, c.buf)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return nil, err
		}
		c.left = c.buf[:n]
	}
	f, rest := nextFrame(c.left)
	c.left = rest
	if f == nil {
		return c.Read()
	}
	return append([]byte(nil), f...), nil
}

func (c *card) Write(f []byte) error {
	_, err := unix.Write(c.fd, f)
	return err
}

// nextFrame takes the first frame out of what one read returned. In front of
// each stands a header with its length, and each starts at a multiple of four.
func nextFrame(b []byte) (frame, rest []byte) {
	if len(b) < unix.SizeofBpfHdr {
		return nil, nil
	}
	size, head := int(binary.NativeEndian.Uint32(b[8:])), int(binary.NativeEndian.Uint16(b[16:]))
	if head+size > len(b) {
		return nil, nil
	}
	return b[head : head+size], b[min(len(b), (head+size+3)&^3):]
}
