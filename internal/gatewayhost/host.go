// Package gatewayhost holds what the programs of a gateway or exit server
// share: where things are installed and how the machine is described.
package gatewayhost

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/user"
	"strconv"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// Places on an installed machine.
const (
	ConfigDir   = "/etc/cavevpn"
	HostFile    = ConfigDir + "/host.json"
	ResolverDir = ConfigDir + "/resolver"
	ProgramDir  = "/usr/lib/cavevpn"
	FilterSeed  = "/usr/share/cavevpn/filters"
	Panel       = "/usr/share/cavevpn/panel"
	Filters     = "/var/lib/cavevpn-filters"
	DaemonState = "/var/lib/cavevpn-gateway"
	DaemonRun   = "/run/cavevpn-gateway"
	Console     = DaemonRun + "/console.sock"

	DaemonUser   = "cavevpn"
	ResolverUser = "cavevpn-dns"
)

// ErrNotSetUp means that setup never ran on this machine.
var ErrNotSetUp = errors.New("this machine is not set up")

// LoadHost reads the description only root can change.
func LoadHost(path string) (netstate.Host, error) {
	var h netstate.Host
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return h, ErrNotSetUp
	}
	if err != nil {
		return h, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields() // a typing error here would change a firewall
	if err := d.Decode(&h); err != nil {
		return h, fmt.Errorf("%s is damaged: %w", path, err)
	}
	return h, h.Validate()
}

// UID finds a system user that the package created.
func UID(name string) (int, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(u.Uid)
}

// GID finds the group of the same name.
func GID(name string) (int, error) {
	g, err := user.LookupGroup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(g.Gid)
}

// Notify tells systemd about a state such as READY=1. Without systemd it does
// nothing.
func Notify(state string) error {
	path := os.Getenv("NOTIFY_SOCKET")
	if path == "" {
		return nil
	}
	c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = c.Write([]byte(state))
	return err
}
