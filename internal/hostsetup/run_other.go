//go:build !linux

package hostsetup

import (
	"context"
	"errors"
	"time"

	"github.com/train-cell/cavevpn/internal/netstate"
)

var errLinux = errors.New("this works only on the Linux machine that is the gateway or exit server")

func Look() (Facts, error) { return Facts{}, errLinux }
func Apply(context.Context, Plan, Facts, *netstate.Host, time.Duration) error {
	return errLinux
}
func Settled(context.Context) error              { return errLinux }
func Ready(context.Context, time.Duration) error { return errLinux }
func Confirm(context.Context) error              { return errLinux }
func Undo(context.Context) error                 { return errLinux }
func Uninstall(context.Context, bool) error      { return errLinux }
func AfterBoot() error                           { return errLinux }
func Folders() []string                          { return nil }
