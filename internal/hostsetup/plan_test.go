package hostsetup

import (
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/train-cell/cavevpn/internal/netstate"
)

func addr(s string) netip.Addr     { return netip.MustParseAddr(s) }
func prefix(s string) netip.Prefix { return netip.MustParsePrefix(s) }
func port(proto string, n uint16) netstate.Port {
	return netstate.Port{Protocol: proto, Port: n}
}

func server() Facts {
	return Facts{
		Interfaces: []Interface{{"eth0", []netip.Prefix{prefix("203.0.113.9/24"), prefix("2001:db8:9::9/64")}}},
		Default4:   "eth0", Default6: "eth0", Source4: addr("203.0.113.9"), Source6: addr("2001:db8:9::9"),
		Listening: []Socket{
			{port("tcp", 22), netip.IPv4Unspecified(), "sshd"}, {port("tcp", 22), netip.IPv6Unspecified(), "sshd"},
			{port("tcp", 443), netip.IPv4Unspecified(), "nginx"}, {port("tcp", 5432), addr("127.0.0.1"), "postgres"}, {port("udp", 68), addr("203.0.113.9"), "systemd-network"},
		},
		SSH: &Session{Port: 22},
	}
}

func home() Facts {
	return Facts{
		Interfaces: []Interface{{"eth0", []netip.Prefix{prefix("192.168.1.10/24"), prefix("fd12:3456::10/64")}}},
		Default4:   "eth0", Source4: addr("192.168.1.10"), Listening: []Socket{{port("tcp", 22), netip.IPv4Unspecified(), "sshd"}},
	}
}

func problem(t *testing.T, err error, code string) {
	t.Helper()
	if p, ok := IsProblem(err); !ok || p.Code != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}

func TestExitPlanNamesEverythingThatCloses(t *testing.T) {
	p, err := Make(server(), Options{Role: netstate.RoleExit}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Closes) != 1 || p.Closes[0].Program != "nginx" || !slices.Equal(p.Stays, []netstate.Port{port("tcp", 22)}) || !slices.Equal(p.Opens, []netstate.Port{port("udp", 51820)}) {
		t.Fatalf("%+v", p)
	}
	h := p.Host
	if h.Public4 != addr("203.0.113.9") || h.Public6 != addr("2001:db8:9::9") || len(h.Endpoints) != 2 || !h.Dedicated || !p.Changes {
		t.Fatalf("%+v", h)
	}
	p, err = Make(server(), Options{Role: netstate.RoleExit, Keep: []netstate.Port{port("tcp", 443)}}, nil)
	if err != nil || len(p.Closes) != 0 || !slices.Contains(p.Stays, port("tcp", 443)) {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestNobodyIsLockedOut(t *testing.T) {
	f := server()
	f.SSH.Port = 2222
	_, err := Make(f, Options{Role: netstate.RoleExit}, nil)
	problem(t, err, "ssh-port-silent")
	_, err = Make(server(), Options{Role: netstate.RoleExit, SSHPort: 2200}, nil)
	problem(t, err, "ssh-port-silent")
	f = server()
	f.SSH.Port = 0
	f.Listening = f.Listening[2:]
	_, err = Make(f, Options{Role: netstate.RoleExit}, nil)
	problem(t, err, "ssh-port-unknown")
	f = server()
	f.Listening = append(f.Listening, Socket{port("tcp", 2222), netip.IPv4Unspecified(), "other"})
	p, err := Make(f, Options{Role: netstate.RoleExit, SSHPort: 2222}, nil)
	if err != nil || !slices.Contains(p.Notes, "this-session-uses-another-port") {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestUnknownPublicAddressIsAskedFor(t *testing.T) {
	f := server()
	f.Interfaces[0].Addresses = []netip.Prefix{prefix("10.0.0.5/24")}
	f.Source4, f.Source6 = addr("10.0.0.5"), netip.Addr{}
	_, err := Make(f, Options{Role: netstate.RoleExit}, nil)
	problem(t, err, "endpoint-needed")
	p, err := Make(f, Options{Role: netstate.RoleExit, Endpoint: addr("198.51.100.7")}, nil)
	if err != nil || p.Host.Public4.IsValid() || !slices.Contains(p.Notes, "egress-unknown") || !slices.Contains(p.Notes, "no-ipv6") {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestTunnelRangeStaysClearOfOthers(t *testing.T) {
	f := home()
	f.Routes = []netip.Prefix{prefix("10.64.0.0/11")}
	for range 50 {
		p, err := Make(f, Options{Role: netstate.RoleGateway}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if p.Host.Tunnel4.Overlaps(f.Routes[0]) || !prefix("10.64.0.0/10").Contains(p.Host.Tunnel4.Addr()) {
			t.Fatal(p.Host.Tunnel4)
		}
	}
	_, err := Make(f, Options{Role: netstate.RoleGateway, Tunnel4: prefix("192.168.0.0/16")}, nil)
	problem(t, err, "range-taken")
	f.Routes = []netip.Prefix{prefix("10.0.0.0/8")}
	_, err = Make(f, Options{Role: netstate.RoleGateway}, nil)
	problem(t, err, "range-taken")
}

func TestSecondRunChangesNothing(t *testing.T) {
	for _, r := range []struct {
		f    Facts
		role netstate.Role
	}{{home(), netstate.RoleGateway}, {server(), netstate.RoleExit}} {
		first, err := Make(r.f, Options{Role: r.role}, nil)
		if err != nil {
			t.Fatal(err)
		}
		f := r.f
		f.Interfaces = append(f.Interfaces, Interface{"cavevpn0", []netip.Prefix{netip.PrefixFrom(first.Host.Gateway4(), 24), netip.PrefixFrom(first.Host.Gateway6(), 64)}})
		f.Listening = append(f.Listening, Socket{port("udp", 51820), netip.IPv4Unspecified(), ""})
		again, err := Make(f, Options{Role: r.role}, &first.Host)
		if err != nil || again.Changes {
			t.Fatalf("%s: %+v %v", r.role, again, err)
		}
		more, err := Make(f, Options{Role: r.role, Keep: []netstate.Port{port("tcp", 443)}}, &first.Host)
		if err != nil || !more.Changes || more.Host.Tunnel4 != first.Host.Tunnel4 || more.Host.Tunnel6 != first.Host.Tunnel6 {
			t.Fatalf("%s: %+v %v", r.role, more, err)
		}
	}
	h, _ := Make(home(), Options{Role: netstate.RoleGateway}, nil)
	_, err := Make(server(), Options{Role: netstate.RoleExit}, &h.Host)
	problem(t, err, "other-role")
}

// Removing the package keeps the devices, so their addresses have to stay too.
func TestSetupAfterRemovalKnowsTheOldAddresses(t *testing.T) {
	old, err := Make(server(), Options{Role: netstate.RoleExit, Name: "Our server", Port: 40000}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Make(server(), Options{Role: netstate.RoleExit, Last: &old.Host}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Host.Tunnel4 != old.Host.Tunnel4 || p.Host.Tunnel6 != old.Host.Tunnel6 || p.Host.ListenPort != 40000 || p.Host.Name != "Our server" || !p.Changes {
		t.Fatalf("%+v", p.Host)
	}
	f := server()
	f.Routes = append(f.Routes, old.Host.Tunnel4)
	p, err = Make(f, Options{Role: netstate.RoleExit, Last: &old.Host}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Host.Tunnel4 == old.Host.Tunnel4 || !slices.Contains(p.Notes, "devices-join-again") {
		t.Fatalf("the range belongs to somebody else now, and nobody is told: %+v", p)
	}
	other := old.Host
	other.Role = netstate.RoleGateway
	p, err = Make(server(), Options{Role: netstate.RoleExit, Last: &other}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Host.Tunnel4 == old.Host.Tunnel4 {
		t.Fatal("an exit server took the range of a gateway")
	}
}

func TestOwnResolverBringsItsFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the setup of a server runs only on Linux, and this one is about its paths")
	}
	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	anchor := write("root.key", "one")
	file := write("dns.json", `{"providerId":"own","servers":["192.0.2.53:853"],"tlsName":"dns.example","trustAnchorFile":"`+anchor+`"}`)
	read := func(before *netstate.Host) Plan {
		o := Options{Role: netstate.RoleExit}
		if err := o.ReadResolver(file); err != nil {
			t.Fatal(err)
		}
		p, err := Make(server(), o, before)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := read(nil)
	kept := p.Host.Upstream.TrustAnchorFile
	if !strings.HasPrefix(kept, "/etc/cavevpn/resolver/") || string(p.Files[kept]) != "one" {
		t.Fatalf("%q %v", kept, p.Files)
	}
	if read(&p.Host).Changes {
		t.Fatal("the same files are no change")
	}
	write("root.key", "two")
	if q := read(&p.Host); !q.Changes || q.Host.Upstream.TrustAnchorFile == kept {
		t.Fatal("new content was not noticed")
	}
	if err := (&Options{}).ReadResolver(write("bad.json", `{"providerId":"own","caFile":"/does/not/exist"}`)); err == nil {
		t.Fatal("a file that is missing was accepted")
	}
}

func TestPortOfAnotherTunnelIsNotTaken(t *testing.T) {
	f := server()
	f.Listening = append(f.Listening, Socket{port("udp", 51820), netip.IPv4Unspecified(), ""})
	_, err := Make(f, Options{Role: netstate.RoleExit}, nil)
	problem(t, err, "port-taken")
	if p, err := Make(f, Options{Role: netstate.RoleExit, Port: 51821}, nil); err != nil || p.Host.ListenPort != 51821 {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestGatewayAnnouncesLocalAddressesOnly(t *testing.T) {
	f := home()
	f.Interfaces[0].Addresses = append(f.Interfaces[0].Addresses, prefix("2001:db8::5/64"))
	p, err := Make(f, Options{Role: netstate.RoleGateway}, nil)
	if err != nil || !slices.Equal(p.Host.Endpoints, []netip.Addr{addr("192.168.1.10"), addr("fd12:3456::10")}) {
		t.Fatalf("%+v %v", p.Host.Endpoints, err)
	}
	if !slices.Contains(p.Notes, "one-interface") || p.Host.LANIface != "eth0" || p.Host.WANIface != "eth0" || !slices.Contains(p.Host.Management, port("tcp", 22)) {
		t.Errorf("%+v %v", p.Host, p.Notes)
	}
}

func TestWhoMayConfirm(t *testing.T) {
	p := Pending{Boot: "now", Applied: 100, SSH: true}
	for name, c := range map[string]struct {
		boot string
		s    *Session
		want string
	}{
		"a new connection":                 {"now", &Session{Started: 101}, ""},
		"the connection that ran setup":    {"now", &Session{Started: 40}, "same-session"},
		"one that opened in the same tick": {"now", &Session{Started: 100}, "same-session"},
		"tmux, whose age is unknown":       {"now", &Session{}, "same-session"},
		"the keyboard of the machine":      {"now", nil, "needs-ssh"},
		"after a restart":                  {"later", &Session{Started: 900}, "restarted"},
	} {
		err := p.Accepts(c.boot, c.s)
		got := ""
		if x, ok := IsProblem(err); ok {
			got = x.Code
		}
		if got != c.want || (err == nil) != (c.want == "") {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	p.SSH = false
	if err := p.Accepts("now", nil); err != nil {
		t.Errorf("a setup made at the machine needs no SSH: %v", err)
	}
}
