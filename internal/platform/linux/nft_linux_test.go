package linux

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/train-cell/cavevpn/internal/platform"
	"github.com/train-cell/cavevpn/internal/policy"
)

// needKernel skips unless the test runs inside the disposable lab container.
// These tests change links, routes and firewall rules.
func needKernel(t *testing.T) {
	t.Helper()
	if os.Getenv("CAVEVPN_LAB") != "1" || os.Geteuid() != 0 {
		t.Skip("needs the disposable lab container")
	}
}

func testPlan() platform.Plan {
	k := func(b byte) []byte { x := make([]byte, 32); x[3] = b; return x }
	return platform.Plan{
		Tunnel: &platform.Tunnel{PrivateKey: k(1), PublicKey: k(2),
			Addresses:  []netip.Prefix{netip.MustParsePrefix("10.82.200.2/32"), netip.MustParsePrefix("fd82:200::2/128")},
			Endpoint:   netip.MustParseAddrPort("192.0.2.9:51820"),
			AllowedIPs: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")}},
		DNS: platform.DNS{Manage: true, Servers: []netip.Addr{netip.MustParseAddr("10.82.200.1")}},
	}
}

func dummyUplink(t *testing.T) {
	t.Helper()
	l := &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: "cvplt-up0"}}
	if err := netlink.LinkAdd(l); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = netlink.LinkDel(l) })
	for _, a := range []string{"192.0.2.2/24", "192.168.77.2/24", "2001:db8:77::2/64"} {
		addr, _ := netlink.ParseAddr(a)
		addr.Flags = unix.IFA_F_NODAD
		if err := netlink.AddrAdd(l, addr); err != nil {
			t.Fatal(err)
		}
	}
	if err := netlink.LinkSetUp(l); err != nil {
		t.Fatal(err)
	}
}

// send reports whether the kernel let one UDP packet out.
func send(t *testing.T, to string, mark int) bool {
	t.Helper()
	d := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		return c.Control(func(fd uintptr) {
			if mark != 0 {
				_ = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_MARK, mark)
			}
		})
	}}
	conn, err := d.Dial("udp", to)
	if err != nil {
		t.Fatalf("dial %s: %v", to, err)
	}
	defer conn.Close()
	_, err = conn.Write([]byte("x"))
	if err != nil && !errors.Is(err, unix.EPERM) {
		t.Fatalf("send %s: %v", to, err)
	}
	return err == nil
}

func TestGuardInKernel(t *testing.T) {
	needKernel(t)
	dummyUplink(t)
	t.Cleanup(func() { _ = removeGuard() })

	p := testPlan()
	soon := time.Now().Add(1500 * time.Millisecond)
	p.LAN = []platform.LANAllow{{Prefix: netip.MustParsePrefix("192.168.77.0/28"), Protocol: "udp", Port: 9999, ExpiresAt: &soon}}
	first, err := applyGuard(policy.BuildGuard(p, time.Now()), guardOptions{Endpoints: []netip.AddrPort{p.Tunnel.Endpoint}, Forwarding: true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !first.Ours || !first.Blocks || len(first.Leases) != 1 {
		t.Fatalf("unexpected guard: %+v", first)
	}

	for _, c := range []struct {
		to   string
		mark int
		want bool
	}{
		{"192.0.2.1:443", 0, false},
		{"[2001:db8:77::1]:443", 0, false},
		{"192.0.2.9:51820", 0, false},
		{"192.0.2.9:51820", transportMark, true},
		{"192.0.2.9:443", transportMark, false},
		{"192.168.77.3:9999", 0, true},
		{"192.168.77.3:9998", 0, false},
		{"192.168.77.20:9999", 0, false}, // outside the /28
		{"127.0.0.1:9", 0, true},
	} {
		if got := send(t, c.to, c.mark); got != c.want {
			t.Errorf("to %s mark %#x: sent=%v, want %v", c.to, c.mark, got, c.want)
		}
	}

	live, err := readGuard()
	if err != nil {
		t.Fatal(err)
	}
	if live.GuardDrops < 6 {
		t.Errorf("drops were not counted: %d", live.GuardDrops)
	}
	time.Sleep(time.Until(soon) + 200*time.Millisecond)
	if send(t, "192.168.77.3:9999", 0) {
		t.Error("the LAN exception outlived its end")
	}

	again, err := applyGuard(policy.BuildGuard(testPlan(), time.Now()), guardOptions{}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if again.Epoch != first.Epoch || again.GuardDrops < live.GuardDrops {
		t.Errorf("counters restarted: %+v after %+v", again, live)
	}
	same, err := applyGuard(policy.BuildGuard(testPlan(), time.Now()), guardOptions{}, time.Now())
	if err != nil || same.Digest != again.Digest {
		t.Errorf("the same plan gave another table: %v %s %s", err, same.Digest, again.Digest)
	}
}

func TestGuardNoticesForeignRule(t *testing.T) {
	needKernel(t)
	t.Cleanup(func() { _ = removeGuard() })
	was, err := applyGuard(policy.BootGuard(), guardOptions{}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c, _ := nftables.New()
	tab := &nftables.Table{Name: tableName, Family: nftables.TableFamilyINet}
	c.InsertRule(&nftables.Rule{Table: tab, Chain: &nftables.Chain{Name: chainLeaving, Table: tab},
		Exprs: []expr.Any{&expr.Verdict{Kind: expr.VerdictAccept}}})
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	is, err := readGuard()
	if err != nil {
		t.Fatal(err)
	}
	if is.Digest == was.Digest {
		t.Error("an added accept rule went unnoticed")
	}
}

func TestGuardLeavesForeignTablesAlone(t *testing.T) {
	needKernel(t)
	c, _ := nftables.New()
	other := c.AddTable(&nftables.Table{Name: "cvplt_other", Family: nftables.TableFamilyINet})
	same := c.AddTable(&nftables.Table{Name: tableName, Family: nftables.TableFamilyINet})
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.DelTable(other); _ = c.Flush() })

	if _, err := applyGuard(policy.BootGuard(), guardOptions{}, time.Now()); !errors.Is(err, errForeignTable) {
		t.Errorf("took over a table that is not ours: %v", err)
	}
	if err := removeGuard(); !errors.Is(err, errForeignTable) {
		t.Errorf("removed a table that is not ours: %v", err)
	}
	c.DelTable(same)
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := applyGuard(policy.BootGuard(), guardOptions{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := removeGuard(); err != nil {
		t.Fatal(err)
	}
	ts, _ := c.ListTablesOfFamily(nftables.TableFamilyINet)
	if !slices.ContainsFunc(ts, func(t *nftables.Table) bool { return t.Name == "cvplt_other" }) {
		t.Error("the other table is gone")
	}
}
