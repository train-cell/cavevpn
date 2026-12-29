package linux

import (
	"context"
	"fmt"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestChoose(t *testing.T) {
	ubuntu := Facts{Admin: true, KernelWG: true, Netfilter: true, BootUnit: true, Resolved: true, ResolvConf: ResolvConfResolved}
	desktop := ubuntu
	desktop.NM, desktop.NMWireGuard, desktop.NMDNSMode = true, true, "systemd-resolved"

	cases := []struct {
		name            string
		f               func() Facts
		link, dns       Manager
		dnsMiss, strict []string
	}{
		{"server with systemd-resolved", func() Facts { return ubuntu }, ManagerNone, ManagerResolved, nil, nil},
		{"desktop with NetworkManager", func() Facts { return desktop }, ManagerNM, ManagerNM, nil, nil},
		{"NetworkManager writes resolv.conf itself", func() Facts {
			f := desktop
			f.Resolved, f.NMDNSMode, f.ResolvConf = false, "default", ResolvConfNM
			return f
		}, ManagerNM, ManagerNM, nil, nil},
		{"NetworkManager without WireGuard support", func() Facts {
			f := desktop
			f.NMWireGuard = false
			return f
		}, ManagerNone, ManagerResolved, nil, nil},
		{"NetworkManager told to leave DNS alone", func() Facts {
			f := desktop
			f.NMDNSMode, f.Resolved, f.ResolvConf = "none", false, ResolvConfOther
			return f
		}, ManagerNone, ManagerNone, []string{"systemd-resolved"}, nil},
		{"no DNS manager", func() Facts {
			f := ubuntu
			f.Resolved, f.ResolvConf = false, ResolvConfOther
			return f
		}, ManagerNone, ManagerNone, []string{"systemd-resolved"}, nil},
		{"systemd-resolved runs but programs do not ask it", func() Facts {
			f := ubuntu
			f.ResolvConf = ResolvConfOther
			return f
		}, ManagerNone, ManagerNone, []string{"resolv.conf-managed-by-systemd-resolved"}, nil},
		{"guard unit not installed", func() Facts {
			f := ubuntu
			f.BootUnit = false
			return f
		}, ManagerNone, ManagerResolved, nil, []string{GuardUnit}},
		{"kernel without WireGuard", func() Facts {
			f := ubuntu
			f.KernelWG = false
			return f
		}, ManagerNone, ManagerResolved, nil, []string{"kernel-wireguard"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Choose(c.f())
			if got.Link != c.link || got.DNS != c.dns {
				t.Errorf("link %q dns %q, want %q %q", got.Link, got.DNS, c.link, c.dns)
			}
			if !slices.Equal(got.MissingDNS, c.dnsMiss) || !slices.Equal(got.MissingStrict, c.strict) {
				t.Errorf("missing dns %v strict %v, want %v %v", got.MissingDNS, got.MissingStrict, c.dnsMiss, c.strict)
			}
		})
	}
}

// Nobody answered: that is not the same as "it is not there", and what is really
// missing is still named.
func TestWhatNobodyAnswered(t *testing.T) {
	full := Facts{Admin: true, KernelWG: true, Netfilter: true, IPv6: true, BootUnit: true, Resolved: true, ResolvConf: ResolvConfResolved}
	strict := func(c Choice) []string { return c.MissingStrict }
	dns := func(c Choice) []string { return c.MissingDNS }
	for name, c := range map[string]struct {
		change  func(*Facts)
		what    func(Choice) []string
		missing []string // nil when nobody knows
	}{
		"no guard at boot":                      {func(f *Facts) { f.BootUnit = false }, strict, []string{GuardUnit}},
		"nobody knows the guard at boot":        {func(f *Facts) { f.BootUnit, f.BusSilent = false, true }, strict, nil},
		"no WireGuard, and nobody says more":    {func(f *Facts) { f.KernelWG, f.BootUnit, f.BusSilent = false, false, true }, strict, []string{"kernel-wireguard"}},
		"no systemd-resolved":                   {func(f *Facts) { f.Resolved = false }, dns, []string{"systemd-resolved"}},
		"nobody says who answers names":         {func(f *Facts) { f.Resolved, f.BusSilent = false, true }, dns, nil},
		"NetworkManager did not answer in time": {func(f *Facts) { f.ResolvConf, f.BusSilent = ResolvConfNM, true }, dns, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := full
			c.change(&f)
			got := Choose(f)
			if len(c.what(got)) == 0 {
				t.Fatal("this would go on as if all was there")
			}
			err := got.lacks(c.what(got))
			missing, _ := err.Params["missing"].([]string)
			code, reason := "PROFILE_UNSUPPORTED", ReasonMissing
			if c.missing == nil {
				code, reason = "TIMEOUT", ReasonSilent
			}
			if err.Code != code || !slices.Equal(missing, c.missing) || err.Retryable != (c.missing == nil) || (err.Params["reason"] == ReasonSilent) != (c.missing == nil) {
				t.Errorf("%s %v", err.Code, err.Params)
			}
			if r, need := got.why(c.what(got)); r != reason || !slices.Equal(need, c.missing) {
				t.Errorf("shown as %s %v", r, need)
			}
		})
	}
}

func TestUnanswered(t *testing.T) {
	for _, c := range []struct {
		err    error
		waited time.Duration
		want   string
	}{
		{context.DeadlineExceeded, 5 * time.Second, "fail"},
		{context.DeadlineExceeded, 5*time.Second - time.Microsecond, "fail"},
		{context.DeadlineExceeded, time.Second, "unknown"},
		{context.Canceled, 5 * time.Second, "unknown"},
	} {
		if got := unanswered(c.err, c.waited); got != c.want {
			t.Errorf("%v after %v: %s", c.err, c.waited, got)
		}
	}
}

func TestSilent(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{fmt.Errorf("asking: %w", context.DeadlineExceeded), true},
		{context.Canceled, true},
		{dbus.Error{Name: "org.freedesktop.DBus.Error.NoReply"}, true},
		{dbus.Error{Name: "org.freedesktop.DBus.Error.Timeout"}, true},
		{dbus.Error{Name: "org.freedesktop.DBus.Error.TimedOut"}, true},
		{dbus.Error{Name: "org.freedesktop.systemd1.NoSuchUnit"}, false},
		{dbus.Error{Name: "org.freedesktop.DBus.Error.FileNotFound"}, false},
		{dbus.Error{Name: "org.freedesktop.DBus.Error.AccessDenied"}, false},
		{io.EOF, false},
	} {
		if silent(c.err) != c.want {
			t.Errorf("%v: %t", c.err, !c.want)
		}
	}
}

func TestClassifyResolvConf(t *testing.T) {
	for _, c := range []struct {
		target, content string
		want            ResolvConf
	}{
		{"../run/systemd/resolve/stub-resolv.conf", "nameserver 127.0.0.53\n", ResolvConfResolved},
		{"", "# copied\nnameserver 127.0.0.53\noptions edns0\n", ResolvConfResolved},
		{"", "# Generated by NetworkManager\nnameserver 192.0.2.1\n", ResolvConfNM},
		{"", "nameserver 127.0.0.53\nnameserver 192.0.2.1\n", ResolvConfOther},
		{"", "nameserver 192.0.2.1\n", ResolvConfOther},
		{"", "", ResolvConfOther},
	} {
		if got := ClassifyResolvConf(c.target, c.content); got != c.want {
			t.Errorf("%q %q: got %s, want %s", c.target, c.content, got, c.want)
		}
	}
}

func TestOnBattery(t *testing.T) {
	if onBattery([]powerSupply{{"Mains", "1", ""}}) != nil {
		t.Error("a desktop has no battery state")
	}
	if b := onBattery([]powerSupply{{"Battery", "", "System"}, {"Mains", "0", ""}}); b == nil || !*b {
		t.Error("unplugged laptop")
	}
	if b := onBattery([]powerSupply{{"Battery", "", "System"}, {"USB", "1", ""}}); b == nil || *b {
		t.Error("laptop charging over USB")
	}
	if onBattery([]powerSupply{{"Battery", "", "Device"}}) != nil {
		t.Error("the battery of a mouse is not ours")
	}
}

func TestTunnelMTU(t *testing.T) {
	for _, c := range []struct {
		uplink int
		v6     bool
		want   int
	}{{1500, true, 1420}, {0, true, 1420}, {1492, true, 1412}, {1300, true, 1280}, {1300, false, 1220}, {9000, true, 8920}} {
		if got := tunnelMTU(c.uplink, c.v6); got != c.want {
			t.Errorf("uplink %d: got %d, want %d", c.uplink, got, c.want)
		}
	}
}

func TestEntryMarks(t *testing.T) {
	all := entryMarks([]string{"default via tunnel", "unreachable 4", "unreachable 6"})
	if all != entryMarks([]string{"unreachable 6", "default via tunnel", "unreachable 4"}) {
		t.Error("the order the kernel lists entries in must not matter")
	}
	if !sameOrFewer(entryMarks([]string{"unreachable 4"}), all) {
		t.Error("what a crash left behind is still ours")
	}
	if sameOrFewer(entryMarks([]string{"unreachable 4", "198.51.100.0/24 via 10.0.0.1"}), all) {
		t.Error("an entry somebody added is not ours")
	}
	if sameOrFewer(all, "") {
		t.Error("an empty record proves nothing")
	}
}

func TestRefusalIsRecognised(t *testing.T) {
	if !refused(fmt.Errorf("set DNS: %w", dbus.Error{Name: "org.freedesktop.DBus.Error.InteractiveAuthorizationRequired"})) {
		t.Error("a refusal of the system service must not look like an internal error")
	}
	if refused(dbus.Error{Name: "org.freedesktop.DBus.Error.NoReply"}) || refused(nil) {
		t.Error("a silent service is not a refusal")
	}
}
