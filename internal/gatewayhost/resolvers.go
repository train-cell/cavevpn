package gatewayhost

import (
	"net/netip"

	"github.com/train-cell/cavevpn/internal/netstate"
)

// Resolver is an encrypted name service a gateway can use.
//
// The desktop app has the same list in internal/resolver, and a test compares
// the two. It is not imported, because the network helper with its rights would
// then carry the code that starts a resolver.
type Resolver struct {
	netstate.Upstream
	Name   string
	Policy string // where the operator describes what it keeps
}

func service(id, name, tls, policy string, addrs ...string) Resolver {
	r := Resolver{Name: name, Policy: policy, Upstream: netstate.Upstream{ProviderID: id, TLSName: tls}}
	for _, a := range addrs {
		r.Servers = append(r.Servers, netip.AddrPortFrom(netip.MustParseAddr(a), 853))
	}
	return r
}

// Resolvers lists the services to choose from. The first one is suggested.
var Resolvers = []Resolver{
	service("quad9-secured", "Quad9", "dns.quad9.net", "https://quad9.net/service/privacy/", "9.9.9.9", "149.112.112.112", "2620:fe::fe", "2620:fe::9"),
	service("mullvad-dns", "Mullvad DNS", "dns.mullvad.net", "https://mullvad.net/en/help/dns-over-https-and-dns-over-tls", "194.242.2.2", "2a07:e340::2"),
	service("cloudflare-1111", "Cloudflare 1.1.1.1", "cloudflare-dns.com", "https://developers.cloudflare.com/1.1.1.1/privacy/public-dns-resolver/", "1.1.1.1", "1.0.0.1", "2606:4700:4700::1111", "2606:4700:4700::1001"),
}

// ResolverByID finds a service.
func ResolverByID(id string) (Resolver, bool) {
	for _, r := range Resolvers {
		if r.ProviderID == id {
			return r, true
		}
	}
	return Resolver{}, false
}
