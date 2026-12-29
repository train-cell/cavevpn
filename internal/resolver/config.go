// Package resolver runs the DNS of a computer that filters locally: the relay
// that applications talk to, and behind it Unbound, which encrypts every
// question to the provider the person chose and validates the answers. There is
// no unencrypted way out and no fallback to another resolver.
package resolver

import (
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"regexp"
	"strings"
)

// Provider answers questions over DNS over TLS.
type Provider struct {
	ID          string
	DisplayName string
	Addrs       []netip.Addr
	// TLSName is the name the provider's certificate must carry.
	TLSName string
	Port    uint16 // 0 means 853
	// PolicyURL is where the provider says what it does with questions.
	PolicyURL string
}

func addrs(s ...string) (out []netip.Addr) {
	for _, a := range s {
		out = append(out, netip.MustParseAddr(a))
	}
	return out
}

var catalog = []Provider{
	{ID: "quad9-secured", DisplayName: "Quad9", Addrs: addrs("9.9.9.9", "149.112.112.112", "2620:fe::fe", "2620:fe::9"), TLSName: "dns.quad9.net", PolicyURL: "https://quad9.net/privacy/policy/"},
	{ID: "mullvad-dns", DisplayName: "Mullvad DNS", Addrs: addrs("194.242.2.2", "2a07:e340::2"), TLSName: "dns.mullvad.net", PolicyURL: "https://mullvad.net/en/help/dns-over-https-and-dns-over-tls"},
	{ID: "cloudflare-1111", DisplayName: "Cloudflare 1.1.1.1", Addrs: addrs("1.1.1.1", "1.0.0.1", "2606:4700:4700::1111", "2606:4700:4700::1001"), TLSName: "cloudflare-dns.com", PolicyURL: "https://developers.cloudflare.com/1.1.1.1/privacy/public-dns-resolver/"},
}

// Catalog lists the providers a person can choose from.
func Catalog() []Provider { return append([]Provider(nil), catalog...) }

// LookupProvider finds a provider by its ID.
func LookupProvider(id string) (Provider, bool) {
	for _, p := range catalog {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

// Endpoints are the addresses that must be reachable for the provider to work.
func (p Provider) Endpoints() []netip.AddrPort {
	port := p.Port
	if port == 0 {
		port = 853
	}
	out := make([]netip.AddrPort, len(p.Addrs))
	for i, a := range p.Addrs {
		out[i] = netip.AddrPortFrom(a, port)
	}
	return out
}

// Zone is a response policy zone. The desktop filters in the relay and has
// none. The home gateway and the exit server filter in Unbound.
type Zone struct {
	Name string
	File string
}

// Config is one Unbound instance.
type Config struct {
	Dir      string // private to this instance, so caches are never shared
	Listen   []netip.AddrPort
	Allow    []netip.Prefix // who may ask; empty means this computer only
	Provider Provider
	CABundle string // empty uses the certificates of the system library
	Zones    []Zone // in the order they are checked
}

// rootKeys are the published trust anchors of the DNS root.
var rootKeys = []string{
	". IN DS 20326 8 2 E06D44B80B8F1D39A95C0B0D7C65D08458E880409BBC683457104237C7F8EC8D",
	". IN DS 38696 8 2 683D2D0ACB8C9B712A1948B27F741219298D0A450D612C483AF444A4C0FB2B16",
}

var (
	dnsName  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	fileName = regexp.MustCompile(`^[^"\n\r]+$`)
)

// Render writes the configuration. It fails on anything that would make the
// resolver reachable from the network, or talk without encryption.
func (c Config) Render() (string, error) { return c.render(rootKeys) }

func (c Config) render(anchors []string) (string, error) {
	if len(c.Listen) == 0 || c.Dir == "" || !fileName.MatchString(c.Dir) || !filepath.IsAbs(c.Dir) {
		return "", errors.New("resolver: incomplete configuration")
	}
	if len(c.Provider.Addrs) == 0 || !dnsName.MatchString(c.Provider.TLSName) || c.Provider.Port == 53 {
		return "", errors.New("resolver: a provider with encryption is required")
	}
	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	p("server:")
	for _, l := range c.Listen {
		if !l.IsValid() || l.Addr().IsUnspecified() || l.Port() == 0 {
			return "", errors.New("resolver: listening on every address is not allowed")
		}
		p("  interface: %s@%d", l.Addr(), l.Port())
	}
	p("  access-control: 0.0.0.0/0 refuse")
	p("  access-control: ::/0 refuse")
	allow := c.Allow
	if len(allow) == 0 {
		allow = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	}
	for _, a := range allow {
		if a.Bits() == 0 {
			return "", errors.New("resolver: everybody may not use it")
		}
		p("  access-control: %s allow", a)
	}
	p(`  directory: "%s"`, c.Dir)
	p(`  chroot: ""`)
	p(`  username: ""`)
	p(`  pidfile: ""`)
	p("  do-daemonize: no\n  use-syslog: no\n  verbosity: 0\n  log-queries: no\n  log-replies: no\n  log-local-actions: no\n  log-servfail: no\n  val-log-level: 0")
	p("  hide-identity: yes\n  hide-version: yes\n  num-threads: 1\n  msg-cache-size: 8m\n  rrset-cache-size: 16m\n  key-cache-size: 4m\n  neg-cache-size: 1m")
	p("  edns-buffer-size: 1232\n  max-udp-size: 1232\n  outgoing-num-tcp: 32\n  incoming-num-tcp: 64\n  ede: yes\n  harden-dnssec-stripped: yes\n  val-permissive-mode: no")
	// Otherwise answers would be made up from earlier signed ones, and the check of
	// the provider would pass without a provider.
	p("  aggressive-nsec: no")
	// Many homes have an IPv6 address that leads nowhere, and trying it first costs
	// seconds. Where there is no IPv4 that shows at once, and IPv6 is used.
	p("  prefer-ip4: yes")
	// A connection that was lost must not silence the provider for minutes.
	p("  infra-host-ttl: 60\n  infra-keep-probing: yes")
	// How long it waits follows the answers before. When a fast line gets slow all
	// at once, it would give up its encrypted connection again and again before the
	// new one stands, and answer nothing for 10 to 14 seconds.
	p("  infra-cache-min-rtt: 1000")
	modules := "validator iterator"
	if len(c.Zones) > 0 {
		modules = "respip " + modules
	}
	p(`  module-config: "%s"`, modules)
	for _, a := range anchors {
		p(`  trust-anchor: "%s"`, a)
	}
	if c.CABundle != "" {
		if !fileName.MatchString(c.CABundle) {
			return "", errors.New("resolver: unusable certificate path")
		}
		p(`  tls-cert-bundle: "%s"`, c.CABundle)
	} else {
		// Without one of the two, Unbound trusts nobody and answers nothing.
		p("  tls-system-cert: yes")
	}
	// Answers to the built-in check, see dns.CheckAllowed.
	p("  local-zone: \"check.cavevpn.invalid.\" static")
	p("  local-data: \"allowed.check.cavevpn.invalid. 1 IN A 127.0.0.1\"")
	p("remote-control:\n  control-enable: no")
	for _, z := range c.Zones {
		if !dnsName.MatchString(z.Name) || !fileName.MatchString(z.File) {
			return "", errors.New("resolver: unusable zone")
		}
		p("rpz:\n  name: \"%s\"\n  zonefile: \"%s\"\n  rpz-log: no", z.Name, z.File)
	}
	p("forward-zone:\n  name: \".\"\n  forward-tls-upstream: yes\n  forward-first: no")
	for _, e := range c.Provider.Endpoints() {
		p("  forward-addr: %s@%d#%s", e.Addr(), e.Port(), c.Provider.TLSName)
	}
	return b.String(), nil
}
