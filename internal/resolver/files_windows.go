package resolver

import "github.com/train-cell/cavevpn/internal/dns/relay"

// The runtime directory inherits its access list from the installation.
func giveGroup(*relay.Account, ...string) error { return nil }
