//go:build linux && lab

package netstate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// These tests need a kernel with nftables and an unbound to ask. They run in a
// disposable container, never on somebody's machine.

func nft(t *testing.T, rules string, args ...string) {
	t.Helper()
	c := exec.Command("nft", append(args, "-f", "-")...)
	c.Stdin = strings.NewReader(rules)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, rules)
	}
}

func TestKernelAcceptsRules(t *testing.T) {
	v := testView()
	views := map[string]View{"gateway": v}
	shared := testView()
	shared.Host.Dedicated = false
	views["shared"] = shared
	card := testView()
	card.Host.LANIface = card.Host.WANIface
	views["one card"] = card
	empty := testView()
	empty.Peers, empty.Policy.Rules = nil, nil
	views["no devices"] = empty
	server := testView()
	server.Host.Role, server.Host.LANIface, server.DaemonUID = RoleExit, "", 0
	server.Policy = DefaultPolicy(RoleExit, []string{"ads"})
	for i := range server.Peers {
		server.Peers[i].GroupID = "devices"
	}
	views["exit"] = server
	for name, v := range views {
		t.Run(name, func(t *testing.T) {
			nft(t, v.Main(), "--check")
			nft(t, v.Main())
			nft(t, v.Pause().Main())
			nft(t, v.Main())
		})
	}
	nft(t, v.Namespace(v.Exits["ex-1"]))
	e := v.Exits["ex-1"]
	e.Address6 = e.Endpoint.Addr()
	nft(t, v.Namespace(e), "--check")
}

func TestUnboundAcceptsSettings(t *testing.T) {
	dir := t.TempDir()
	v := testView()
	f := ResolverFiles{StateDir: dir, FilterDir: dir, Control: filepath.Join(dir, "c.sock"), CABundle: "/etc/ssl/certs/ca-certificates.crt", RootAnchor: filepath.Join(dir, "root.key")}
	key, err := os.ReadFile("/usr/share/dns/root.key")
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("root.key", string(key))
	for _, c := range append([]string{OwnBlocks}, Categories...) {
		write(ZoneFile(c), FilterZone(c, []string{"bad.example.com"}))
		write(ExceptionFile(c), ExceptionZone(c, nil))
	}
	for _, pr := range v.Policy.InUse() {
		conf, err := v.Resolver(pr, f)
		if err != nil {
			t.Fatal(err)
		}
		write("unbound.conf", conf)
		if out, err := exec.Command("unbound-checkconf", filepath.Join(dir, "unbound.conf")).CombinedOutput(); err != nil {
			t.Fatalf("%s\n%s", out, conf)
		}
	}
}
