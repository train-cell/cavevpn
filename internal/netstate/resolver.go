package netstate

import (
	"fmt"
	"net/netip"
	"path"
	"strings"
)

// Names that prove a resolver works without asking anybody outside.
const (
	checkZone    = "check.cavevpn.internal"
	AllowedCheck = "allowed." + checkZone
)

// FilterCheck is a name only the given filter answers. When the filter is not
// loaded the resolver says the name does not exist, so an answer proves the
// filter is really in force.
func FilterCheck(category string) string { return category + ".filter-" + checkZone }

// CheckAddress is the answer to every check name. It is reserved for
// documentation and leads nowhere.
var CheckAddress = netip.MustParseAddr("192.0.2.53")

// ResolverFiles is where the helper keeps what one resolver reads.
type ResolverFiles struct {
	StateDir   string // writable by this resolver only
	FilterDir  string // read-only, shared by all resolvers
	Control    string // socket for reloads and statistics
	CABundle   string
	RootAnchor string // copy this resolver may update
	FixedRoot  bool   // the anchor is the owner's own and never updated
}

// ZoneFile is the file name of a filter. Exceptions are separate small files,
// so ending one never means reading a long list again.
func ZoneFile(category string) string      { return category + ".rpz" }
func ExceptionFile(category string) string { return "allow-" + category + ".rpz" }

// ZoneName is the name a filter has inside the resolver.
func ZoneName(category string) string      { return category + ".rpz.cavevpn" }
func ExceptionName(category string) string { return "allow-" + category + ".rpz.cavevpn" }

// OwnBlocks is the list of names the owner blocked.
const OwnBlocks = "own"

// Zones lists the filter zones of a profile in the order they apply. The first
// match decides, so nothing after malware can let malware through.
func (pr Profile) Zones() []string {
	var out []string
	for _, c := range Categories {
		for _, on := range pr.Filters {
			if on == c {
				out = append(out, c)
			}
		}
		if c == "malware" {
			out = append(out, OwnBlocks)
		}
	}
	return out
}

// Resolver writes the settings of the resolver of one profile.
func (v View) Resolver(pr Profile, f ResolverFiles) (string, error) {
	h, up := v.Host, v.Upstream()
	v4, v6 := true, true
	if pr.Mode == ModeExit {
		e, ok := v.Exits[pr.ExitID]
		if !ok {
			return "", invalid("profile %s needs an exit", pr.ID)
		}
		v4, v6 = e.HasV4(), e.HasV6()
	}
	var servers []netip.AddrPort
	for _, s := range up.Servers {
		if s.Addr().Is4() && v4 || s.Addr().Is6() && v6 {
			servers = append(servers, s)
		}
	}
	if len(servers) == 0 {
		return "", invalid("the resolver has no address the exit can carry")
	}

	w := &writer{}
	w.line(0, "server:")
	for _, kv := range [][2]string{
		{"directory", quote(f.StateDir)}, {"chroot", `""`}, {"username", `""`}, {"pidfile", `""`},
		{"do-daemonize", "no"}, {"use-syslog", "no"}, {"verbosity", "0"},
		{"log-queries", "no"}, {"log-replies", "no"}, {"log-local-actions", "no"}, {"log-servfail", "no"}, {"val-log-level", "0"},
		{"interface", v.Host.Resolver4(pr.Slot).String()}, {"interface", h.Resolver6(pr.Slot).String()},
		{"port", "53"}, {"ip-freebind", "yes"},
		{"access-control", "0.0.0.0/0 refuse"}, {"access-control", "::/0 refuse"},
		{"access-control", h.Tunnel4.String() + " allow"}, {"access-control", h.Tunnel6.String() + " allow"},
		{"num-threads", "1"}, {"msg-cache-size", "8m"}, {"rrset-cache-size", "16m"}, {"key-cache-size", "4m"},
		{"prefetch", "yes"}, {"prefetch-key", "yes"}, {"serve-expired", "no"}, {"cache-max-ttl", "86400"},
		{"outgoing-range", "512"}, {"num-queries-per-thread", "256"}, {"edns-buffer-size", "1232"},
		{"hide-identity", "yes"}, {"hide-version", "yes"}, {"harden-glue", "yes"}, {"harden-dnssec-stripped", "yes"},
		{"harden-below-nxdomain", "yes"}, {"qname-minimisation", "yes"}, {"aggressive-nsec", "yes"}, {"deny-any", "yes"},
		{"module-config", `"respip validator iterator"`}, {"val-permissive-mode", "no"}, {"ede", "yes"},
		{"extended-statistics", "yes"}, {"statistics-cumulative", "yes"},
		{"tls-cert-bundle", quote(f.CABundle)},
	} {
		w.line(1, "%s: %s", kv[0], kv[1])
	}
	if f.FixedRoot {
		w.line(1, "trust-anchor-file: %s", quote(f.RootAnchor))
	} else {
		w.line(1, "auto-trust-anchor-file: %s", quote(f.RootAnchor))
	}
	// A public name must never lead a browser to a machine at home.
	for _, p := range append(append([]netip.Prefix{}, local4...), local6...) {
		w.line(1, "private-address: %s", p)
	}
	w.line(1, `local-zone: "%s." static`, checkZone)
	w.line(1, `local-data: "%s. 1 IN A %s"`, AllowedCheck, CheckAddress)

	w.line(0, "remote-control:")
	w.line(1, "control-enable: yes")
	w.line(1, "control-interface: %s", quote(f.Control))
	w.line(1, "control-use-cert: no")

	for _, zone := range pr.Zones() {
		if zone != "malware" && zone != OwnBlocks && !pr.Combined { // combined protection has no exceptions
			w.rpz(ExceptionName(zone), path.Join(f.FilterDir, ExceptionFile(zone)))
		}
		w.rpz(ZoneName(zone), path.Join(f.FilterDir, ZoneFile(zone)))
	}

	w.line(0, "forward-zone:")
	w.line(1, `name: "."`)
	w.line(1, "forward-tls-upstream: yes")
	w.line(1, "forward-first: no") // never ask anybody else
	for _, s := range servers {
		w.line(1, "forward-addr: %s@%d#%s", s.Addr(), s.Port(), up.TLSName)
	}
	return w.String(), nil
}

func (w *writer) rpz(name, file string) {
	w.line(0, "rpz:")
	w.line(1, "name: %s", quote(name))
	w.line(1, "zonefile: %s", quote(file))
	w.line(1, "rpz-log: no")
}

func quote(s string) string { return `"` + strings.NewReplacer(`"`, "", "\n", "").Replace(s) + `"` }

func zoneHead(w *writer) {
	w.line(0, "$TTL 60")
	w.line(0, "@ IN SOA localhost. root.localhost. 1 3600 900 86400 60")
	w.line(0, "@ IN NS localhost.")
}

// FilterZone writes a filter list as a policy zone. A listed name covers
// itself and everything below it.
func FilterZone(category string, domains []string) string {
	w := &writer{}
	zoneHead(w)
	w.line(0, "%s IN A %s", FilterCheck(category), CheckAddress)
	for _, d := range domains {
		w.WriteString(d)
		w.WriteString(" CNAME .\n*.")
		w.WriteString(d)
		w.WriteString(" CNAME .\n")
	}
	return w.String()
}

// ExceptionZone writes the exceptions of one filter. A match also skips the
// weaker filters after it, which is what somebody who opens a page expects.
func ExceptionZone(category string, list []Exception) string {
	w := &writer{}
	zoneHead(w)
	for _, e := range list {
		if e.Category == category && e.Category != "malware" {
			w.line(0, "%s CNAME rpz-passthru.", e.Domain)
			w.line(0, "*.%s CNAME rpz-passthru.", e.Domain)
		}
	}
	return w.String()
}

// ReservedName says whether a name can never exist on the Internet. A list
// made of such names is a sample, not protection.
func ReservedName(d string) bool {
	i := strings.LastIndexByte(d, '.')
	switch d[i+1:] {
	case "invalid", "test", "example", "localhost", "internal", "local":
		return true
	}
	return false
}

// String keeps a profile readable in test output.
func (pr Profile) String() string { return fmt.Sprintf("%s(%s)", pr.ID, pr.Mode) }
