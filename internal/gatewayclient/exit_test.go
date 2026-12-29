package gatewayclient

import (
	"net/netip"

	"github.com/train-cell/cavevpn/internal/nethelper"
	"github.com/train-cell/cavevpn/internal/nethelper/nettest"
)

func saveExit() nethelper.ExitSaveArgs {
	x := nettest.Exit("ex-one")
	x.Expected4, x.Expected6 = netip.MustParseAddr("203.0.113.9"), netip.Addr{}
	return nethelper.ExitSaveArgs{Exit: x, PrivateKey: make([]byte, 32)}
}
